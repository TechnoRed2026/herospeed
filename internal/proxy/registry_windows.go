package proxy

import (
	"encoding/binary"
	"errors"
	"syscall"
)

func registryProxy() (string, string, error) {
	path, _ := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Internet Settings`)
	var key syscall.Handle
	err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, path, 0, syscall.KEY_QUERY_VALUE, &key)
	if err == syscall.ERROR_FILE_NOT_FOUND {
		return "", "", nil
	}
	if err != nil {
		return "", "", errors.New("cannot open Windows Internet Settings")
	}
	defer syscall.RegCloseKey(key)
	read := func(name string, want uint32) ([]byte, error) {
		p, _ := syscall.UTF16PtrFromString(name)
		var typ, size uint32
		err := syscall.RegQueryValueEx(key, p, nil, &typ, nil, &size)
		if err == syscall.ERROR_FILE_NOT_FOUND {
			return nil, nil
		}
		if err != nil || typ != want || size == 0 || size > 1<<20 || size%2 != 0 {
			return nil, errors.New("invalid Windows " + name)
		}
		buf := make([]byte, size)
		if err := syscall.RegQueryValueEx(key, p, nil, &typ, &buf[0], &size); err != nil || typ != want || size%2 != 0 {
			return nil, errors.New("cannot read Windows " + name)
		}
		return buf[:size], nil
	}
	enabled, err := read("ProxyEnable", syscall.REG_DWORD)
	if err != nil || enabled == nil {
		return "", "", err
	}
	if len(enabled) != 4 {
		return "", "", errors.New("invalid Windows ProxyEnable")
	}
	if binary.LittleEndian.Uint32(enabled) == 0 {
		return "", "", nil
	}
	text := func(name string) (string, error) {
		buf, err := read(name, syscall.REG_SZ)
		if err != nil || buf == nil {
			return "", err
		}
		chars := make([]uint16, len(buf)/2)
		if _, err := binary.Decode(buf, binary.LittleEndian, chars); err != nil {
			return "", err
		}
		return syscall.UTF16ToString(chars), nil
	}
	server, err := text("ProxyServer")
	if err != nil || server == "" {
		return "", "", errors.New("cannot read enabled Windows ProxyServer")
	}
	bypass, err := text("ProxyOverride")
	return server, bypass, err
}
