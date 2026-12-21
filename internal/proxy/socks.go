package proxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
)

func socksDialer(proxy *url.URL) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		// net/http can detach its dial context from the request deadline.
		// Bound both the TCP dial and the entire protocol negotiation.
		ctx, cancel := context.WithTimeout(ctx, connectTimeout)
		defer cancel()
		host, portText, err := net.SplitHostPort(address)
		port, portErr := strconv.ParseUint(portText, 10, 16)
		if err != nil || portErr != nil || port == 0 || host == "" || len(host) > 255 {
			return nil, errors.New("invalid SOCKS destination")
		}
		var d net.Dialer
		conn, err := d.DialContext(ctx, network, proxy.Host)
		if err != nil {
			return nil, err
		}
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		switch proxy.Scheme {
		case "socks4", "socks4a":
			err = connect4(ctx, conn, proxy, host, uint16(port))
		default:
			err = connect5(conn, proxy.User, host, uint16(port))
		}
		if !stop() || ctx.Err() != nil {
			err = ctx.Err()
		}
		if err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}
}

func connect4(ctx context.Context, rw io.ReadWriter, proxy *url.URL, host string, port uint16) error {
	ip := net.ParseIP(host)
	remoteDNS := ip == nil && proxy.Scheme == "socks4a"
	if remoteDNS {
		ip = net.IPv4(0, 0, 0, 1)
	} else if ip == nil {
		addrs, err := net.DefaultResolver.LookupIP(ctx, "ip4", host)
		if err != nil || len(addrs) == 0 {
			return errors.New("SOCKS4 could not resolve an IPv4 address")
		}
		ip = addrs[0]
	}
	if ip.To4() == nil {
		return errors.New("SOCKS4 does not support IPv6 destinations")
	}
	request := binary.BigEndian.AppendUint16([]byte{4, 1}, port)
	request = append(request, ip.To4()...)
	request = append(request, proxy.User.Username()...)
	request = append(request, 0)
	if remoteDNS {
		request = append(request, host...)
		request = append(request, 0)
	}
	var reply [8]byte
	if err := exchange(rw, request, reply[:]); err != nil {
		return err
	}
	if reply[0] != 0 || reply[1] != 90 {
		return fmt.Errorf("SOCKS4 connection rejected (code %d)", reply[1])
	}
	return nil
}

// RFC 1928 CONNECT with optional RFC 1929 authentication. Only offer the
// configured method so a rejected password cannot degrade to anonymous mode.
func connect5(rw io.ReadWriter, user *url.Userinfo, host string, port uint16) error {
	var method byte
	if user != nil {
		method = 2
	}
	var reply [4]byte
	if err := exchange(rw, []byte{5, 1, method}, reply[:2]); err != nil {
		return err
	}
	if reply[0] != 5 || reply[1] != method {
		return errors.New("SOCKS5 authentication method rejected")
	}
	if user != nil {
		name := user.Username()
		pass, _ := user.Password()
		auth := append([]byte{1, byte(len(name))}, name...)
		auth = append(auth, byte(len(pass)))
		auth = append(auth, pass...)
		if err := exchange(rw, auth, reply[:2]); err != nil {
			return err
		}
		if reply[0] != 1 || reply[1] != 0 {
			return errors.New("SOCKS5 authentication failed")
		}
	}
	request := []byte{5, 1, 0}
	ip := net.ParseIP(host)
	switch {
	case ip.To4() != nil:
		request = append(request, 1)
		request = append(request, ip.To4()...)
	case ip != nil:
		request = append(request, 4)
		request = append(request, ip.To16()...)
	default:
		request = append(request, 3, byte(len(host)))
		request = append(request, host...)
	}
	request = binary.BigEndian.AppendUint16(request, port)
	if err := exchange(rw, request, reply[:]); err != nil {
		return err
	}
	if reply[0] != 5 || reply[1] != 0 || reply[2] != 0 {
		return fmt.Errorf("SOCKS5 connection rejected (code %d)", reply[1])
	}
	// Consume exactly the bound address and port, leaving tunnel data intact.
	var size int64
	switch reply[3] {
	case 1:
		size = 4
	case 4:
		size = 16
	case 3:
		if _, err := io.ReadFull(rw, reply[:1]); err != nil {
			return err
		}
		size = int64(reply[0])
	default:
		return errors.New("invalid SOCKS5 address type")
	}
	_, err := io.CopyN(io.Discard, rw, size+2)
	return err
}

func exchange(rw io.ReadWriter, request, response []byte) error {
	if _, err := rw.Write(request); err != nil {
		return err
	}
	_, err := io.ReadFull(rw, response)
	return err
}
