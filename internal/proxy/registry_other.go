//go:build !windows

package proxy

func registryProxy() (string, string, error) { return "", "", nil }
