// Package relaycli provides the TLS relay subcommand used for local or public
// deployments. It only forwards encrypted WebSocket frames and metadata.
package relaycli

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"vapralan/internal/remote"
)

func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vapralan relay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", "127.0.0.1:18443", "relay TLS 监听地址（本机模拟默认仅回环）")
	certFile := fs.String("tls-cert", "", "TLS 服务器证书 PEM（公网部署请用受信任证书）")
	keyFile := fs.String("tls-key", "", "TLS 服务器私钥 PEM")
	devOut := fs.String("dev-cert-out", "", "生成并保存本机开发用自签证书的目录")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "用法: vapralan relay [选项]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "relay 不接受位置参数")
		return 2
	}
	if (*certFile == "") != (*keyFile == "") {
		fmt.Fprintln(stderr, "-tls-cert 和 -tls-key 必须同时提供")
		return 2
	}
	var cert tls.Certificate
	var err error
	caFileForOutput := ""
	if *devOut != "" {
		if *certFile != "" || *keyFile != "" {
			fmt.Fprintln(stderr, "-dev-cert-out 不能与 -tls-cert/-tls-key 同时使用")
			return 2
		}
		cert, caFileForOutput, err = loadOrCreateDevCertificate(*devOut)
		if err != nil {
			fmt.Fprintf(stderr, "生成开发证书失败: %v\n", err)
			return 1
		}
	} else {
		if *certFile == "" {
			fmt.Fprintln(stderr, "中继必须使用 TLS：请用 -tls-cert/-tls-key 配置受信任证书，或在本机模拟时用 -dev-cert-out <目录> 生成自签证书。未监听，不回退到明文。")
			return 2
		}
		cert, err = tls.LoadX509KeyPair(*certFile, *keyFile)
		if err != nil {
			fmt.Fprintf(stderr, "加载 TLS 证书失败: %v\n", err)
			return 1
		}
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		fmt.Fprintf(stderr, "relay 监听失败: %v\n", err)
		return 1
	}
	port := 0
	if a, ok := ln.Addr().(*net.TCPAddr); ok {
		port = a.Port
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	relay := remote.NewRelay(stderr)
	tlsLn := tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}})
	fp, _ := remote.CertificateFingerprint(cert)
	if fp == "" {
		fp = "unavailable"
	}
	fmt.Fprintf(stdout, "RELAY_URL=https://%s\n", net.JoinHostPort(host, fmt.Sprint(port)))
	fmt.Fprintf(stdout, "RELAY_CERT_SHA256=%s\n", fp)
	if caFileForOutput != "" {
		fmt.Fprintf(stdout, "RELAY_CA_FILE=%s\n", caFileForOutput)
	}
	fmt.Fprintln(stdout, "TLS-only opaque encrypted relay; it does not decrypt, parse, name or write transferred file bytes.")
	fmt.Fprintln(stdout, "本机模拟：用 -remote-relay 上面的 https 地址和 -remote-ca 所生成 PEM 启动 vapralan；真实公网请使用受信任域名证书且两者应在同一可达网络。")
	server := &http.Server{Handler: relay, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 64 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(tlsLn) }()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "relay 服务错误: %v\n", err)
			return 1
		}
	case <-ctx.Done():
		relay.Close()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = server.Shutdown(shutdown)
		cancel()
	}
	return 0
}

func loadOrCreateDevCertificate(dir string) (tls.Certificate, string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	certPath := filepath.Join(abs, "relay-cert.pem")
	keyPath := filepath.Join(abs, "relay-key.pem")
	_, certErr := os.Stat(certPath)
	_, keyErr := os.Stat(keyPath)
	certThere := certErr == nil
	keyThere := keyErr == nil
	if certThere != keyThere {
		return tls.Certificate{}, "", errors.New("开发证书目录中只存在证书或私钥之一；请清除后重试")
	}
	if certThere && keyThere {
		cert, err := tls.LoadX509KeyPair(certPath, keyPath)
		return cert, certPath, err
	}
	if err := os.MkdirAll(abs, 0700); err != nil {
		return tls.Certificate{}, "", err
	}
	extra := localIPStrings()
	cert, certPEM, keyPEM, err := remote.DevCertificate(extra)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(certPath, certPEM, 0644); err != nil {
		return tls.Certificate{}, "", err
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		_ = os.Remove(certPath)
		return tls.Certificate{}, "", err
	}
	return cert, certPath, nil
}

func localIPStrings() []string {
	var out []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return out
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip != nil && !ip.IsUnspecified() {
			out = append(out, ip.String())
		}
	}
	return out
}
