package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"qas-poc/server"
)

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	config := fs.String("config", "", "配置文件路径（默认 CONFIG_PATH 或 ./config/quark_config.json）")
	addr := fs.String("addr", "127.0.0.1:8710", "监听地址")
	static := fs.String("static", "", "前端构建目录（默认自动探测 web/dist）")
	data := fs.String("data", "", "运行数据目录（默认 TRIM_PKGVAR 或配置文件所在目录）")
	version := fs.String("version", "0.1.0-poc", "版本号")
	mcpReadOnly := fs.Bool("mcp-read-only", false, "MCP 端点只读模式：不暴露写工具（也可用环境变量 QAS_MCP_READ_ONLY=1）")
	fs.Parse(args)

	configPath := mustConfigPath(*config)
	logger := log.New(os.Stdout, "[qas] ", log.LstdFlags)
	staticDir := *static
	if staticDir == "" {
		for _, candidate := range []string{"web/dist", "../web/dist"} {
			if info, err := os.Stat(filepath.Join(candidate, "index.html")); err == nil && !info.IsDir() {
				staticDir = candidate
				break
			}
		}
	}
	instance, err := server.New(server.Options{
		ConfigPath:  configPath,
		DataDir:     *data,
		StaticDir:   staticDir,
		Version:     *version,
		MCPReadOnly: *mcpReadOnly || envTruthy("QAS_MCP_READ_ONLY"),
		Logger:      logger,
	})
	if err != nil {
		fatalf("启动失败: %v", err)
	}

	// Go's "tcp" listener turns 0.0.0.0:PORT into a dual-stack [::]:PORT socket
	// on Linux, which silently exposes the console over public IPv6 when the
	// launcher passes the wildcard address. Default to IPv4 only; IPv6 requires
	// the explicit network.listen_ipv6 opt-in in the config.
	listenNetwork := listenProtocol(instance.ListenIPv6Enabled())
	listener, err := net.Listen(listenNetwork, *addr)
	if err != nil {
		instance.FlushDownloads()
		fatalf("启动失败: 监听 %s（%s）: %v", *addr, listenNetwork, err)
	}

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           instance.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	label := staticDir
	if label == "" {
		label = "未构建（仅 API）"
	}
	logger.Printf("配置 %s · 静态资源 %s", configPath, label)
	if instance.ListenIPv6Enabled() {
		logger.Printf("监听网络：IPv4 + IPv6（设置中已显式开启；公网 IPv6 可直接访问，请自行用防火墙/反向代理限制来源）")
	} else {
		logger.Printf("监听网络：仅 IPv4（IPv6 监听默认关闭）")
	}
	logger.Printf("控制台地址 http://%s", listener.Addr())
	err = httpServer.Serve(listener)
	// A graceful stop (SIGTERM, NAS upgrade) must not lose the batches queued in
	// the last seconds: the queue writer coalesces its writes, so flush once more
	// here before the process goes away.
	instance.FlushDownloads()
	instance.FlushNotifications()
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatalf("启动失败: %v", err)
	}
}

// listenProtocol selects the socket family used by cmdServe. A plain "tcp"
// wildcard address is dual-stack on Linux; "tcp4" keeps IPv6 off until the
// operator explicitly enables network.listen_ipv6.
func listenProtocol(allowIPv6 bool) string {
	if allowIPv6 {
		return "tcp"
	}
	return "tcp4"
}
