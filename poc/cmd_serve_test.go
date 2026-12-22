package main

import "testing"

func TestListenProtocolDefaultsToIPv4Only(t *testing.T) {
	if got := listenProtocol(false); got != "tcp4" {
		t.Fatalf("默认监听协议 = %q，want tcp4（避免 0.0.0.0 在 Linux 上变成双栈 [::]）", got)
	}
	if got := listenProtocol(true); got != "tcp" {
		t.Fatalf("显式开启 IPv6 后监听协议 = %q，want tcp（双栈）", got)
	}
}
