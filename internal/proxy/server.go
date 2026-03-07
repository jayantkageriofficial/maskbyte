// Package proxy implements the TCP/TLS listener and HTTP reverse-proxy layer
// that sits in front of upstream services, feeding every connection through
// the firewall before forwarding.
package proxy

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"

	"go_clok/internal/config"
	"go_clok/internal/fingerprint"
	"go_clok/internal/firewall"
	"go_clok/internal/store"
)

// ─── Context keys ─────────────────────────────────────────────────────────────

type contextKey string

const (
	ctxKeyIP          contextKey = "fw_remote_ip"
	ctxKeyFingerprint contextKey = "fw_fingerprint"
	ctxKeyJA3         contextKey = "fw_ja3"
	ctxKeyJA4         contextKey = "fw_ja4"
)

// ─── Server ───────────────────────────────────────────────────────────────────

// Server manages one TCP listener per configured port, enforcing all firewall
// rules and reverse-proxying accepted traffic to the configured upstream.
type Server struct {
	cfg   *config.Config
	fw    *firewall.Firewall
	store *store.RedisStore
}

// NewServer creates a Server and seeds the good-IP set in Redis from config.
func NewServer(cfg *config.Config, redisStore *store.RedisStore) (*Server, error) {
	fw := firewall.NewFirewall(cfg, redisStore)
	s := &Server{cfg: cfg, fw: fw, store: redisStore}

	ctx := context.Background()
	for _, ip := range cfg.GoodIPs {
		if err := redisStore.AddGoodIP(ctx, ip); err != nil {
			log.Printf("[FIREWALL] warning: could not seed good IP %s: %v", ip, err)
		}
	}
	return s, nil
}

// Start launches all configured listeners and blocks until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	var wg sync.WaitGroup
	errCh := make(chan error, len(s.cfg.Listeners))

	for _, lCfg := range s.cfg.Listeners {
		wg.Add(1)
		go func(lCfg config.ListenerConfig) {
			defer wg.Done()
			if err := s.startListener(ctx, lCfg); err != nil {
				errCh <- fmt.Errorf("listener :%d: %w", lCfg.Port, err)
			}
		}(lCfg)
	}

	select {
	case <-ctx.Done():
		log.Println("[FIREWALL] shutting down…")
		wg.Wait()
		return nil
	case err := <-errCh:
		return err
	}
}

// ─── Per-port listener ────────────────────────────────────────────────────────

func (s *Server) startListener(ctx context.Context, lCfg config.ListenerConfig) error {
	upstreamURL, err := url.Parse(lCfg.Upstream)
	if err != nil {
		return fmt.Errorf("invalid upstream URL %q: %w", lCfg.Upstream, err)
	}

	addr := fmt.Sprintf(":%d", lCfg.Port)
	tcpListener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	log.Printf("[FIREWALL] listening on %s  →  %s  (TLS=%v)", addr, lCfg.Upstream, lCfg.TLS)

	// chanListener feeds firewall-checked, optionally TLS-wrapped connections
	// to an http.Server without bypassing ConnContext.
	cl := newChanListener(tcpListener.Addr())

	rp := httputil.NewSingleHostReverseProxy(upstreamURL)
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		log.Printf("[PROXY] upstream error (%s): %v", r.URL, err)
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
	}

	httpSrv := &http.Server{
		Handler:      s.makeHandler(rp),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
		// Inject firewall metadata into each request's context.
		ConnContext: func(hCtx context.Context, conn net.Conn) context.Context {
			mc, ok := conn.(*metaConn)
			if !ok {
				return hCtx
			}
			hCtx = context.WithValue(hCtx, ctxKeyIP, mc.remoteIP)
			hCtx = context.WithValue(hCtx, ctxKeyFingerprint, mc.fingerprint)
			hCtx = context.WithValue(hCtx, ctxKeyJA3, mc.ja3)
			hCtx = context.WithValue(hCtx, ctxKeyJA4, mc.ja4)
			return hCtx
		},
	}

	go func() {
		if err := httpSrv.Serve(cl); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[FIREWALL] HTTP server error on port %d: %v", lCfg.Port, err)
		}
	}()

	// Graceful shutdown when ctx is cancelled.
	go func() {
		<-ctx.Done()
		tcpListener.Close()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutCtx) //nolint:errcheck
		cl.Close()
	}()

	// Accept loop
	for {
		conn, err := tcpListener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
				log.Printf("[FIREWALL] accept error on port %d: %v", lCfg.Port, err)
				continue
			}
		}
		go s.handleConn(ctx, conn, lCfg, cl)
	}
}

// ─── Connection handler ───────────────────────────────────────────────────────

func (s *Server) handleConn(ctx context.Context, conn net.Conn, lCfg config.ListenerConfig, cl *chanListener) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[FIREWALL] panic in handleConn: %v", r)
			conn.Close()
		}
	}()

	// Extract remote IP
	ip, _, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil {
		ip = conn.RemoteAddr().String()
	}

	pConn := newPeekConn(conn)

	// ── TLS fingerprinting (peek before handshake) ────────────────────────────
	var ja3Hash, ja4Hash string
	if lCfg.TLS {
		// 1 KiB is enough for the ClientHello in virtually all real clients.
		data := pConn.Peek(1024)
		if len(data) > 0 {
			if h, err := fingerprint.ComputeJA3(data); err == nil {
				ja3Hash = h
			}
			if h, err := fingerprint.ComputeJA4(data); err == nil {
				ja4Hash = h
			}
		}
	}

	// Prefer JA4 as the combined fingerprint; fall back to JA3.
	fp := ja4Hash
	if fp == "" {
		fp = ja3Hash
	}

	// ── Connection-level firewall check ───────────────────────────────────────
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	blockErr := s.fw.CheckConnection(checkCtx, ip, fp, lCfg.Port)
	cancel()

	if blockErr != nil {
		log.Printf("[FIREWALL] connection blocked  ip=%-15s  reason=%v", ip, blockErr)
		conn.Close()
		return
	}

	// ── TLS upgrade ───────────────────────────────────────────────────────────
	var finalConn net.Conn = pConn
	if lCfg.TLS {
		tlsCfg, err := buildTLSConfig(lCfg)
		if err != nil {
			log.Printf("[FIREWALL] TLS config error (port %d): %v", lCfg.Port, err)
			conn.Close()
			return
		}
		tlsConn := tls.Server(pConn, tlsCfg)
		tlsConn.SetDeadline(time.Now().Add(10 * time.Second)) //nolint:errcheck
		if err := tlsConn.Handshake(); err != nil {
			// Handshake failures are common (scanners, wrong port); log at debug level.
			log.Printf("[FIREWALL] TLS handshake failed  ip=%s: %v", ip, err)
			tlsConn.Close()
			return
		}
		tlsConn.SetDeadline(time.Time{}) //nolint:errcheck
		finalConn = tlsConn
	}

	// ── Deliver to HTTP server ────────────────────────────────────────────────
	mc := &metaConn{
		Conn:        finalConn,
		remoteIP:    ip,
		fingerprint: fp,
		ja3:         ja3Hash,
		ja4:         ja4Hash,
	}

	select {
	case cl.connCh <- mc:
	case <-ctx.Done():
		conn.Close()
	}
}

// ─── HTTP handler ─────────────────────────────────────────────────────────────

// makeHandler wraps the reverse proxy with the HTTP-level firewall middleware.
func (s *Server) makeHandler(rp *httputil.ReverseProxy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		ip, _ := ctx.Value(ctxKeyIP).(string)
		fp, _ := ctx.Value(ctxKeyFingerprint).(string)

		// Fallback: parse IP from the request's RemoteAddr (non-TLS path).
		if ip == "" {
			if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
				ip = h
			} else {
				ip = r.RemoteAddr
			}
		}

		// HTTP-level firewall check
		if err := s.fw.CheckRequest(ctx, ip, fp, r); err != nil {
			log.Printf("[FIREWALL] request blocked  ip=%-15s  reason=%v", ip, err)
			var br firewall.BlockReason
			if errors.As(err, &br) && (br.Rule == "ddos_emergency" || br.Rule == "ddos_ip_ratelimit") {
				http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			} else {
				http.Error(w, "Forbidden", http.StatusForbidden)
			}
			return
		}

		rw := &statusCapture{ResponseWriter: w}
		rp.ServeHTTP(rw, r)

		// Record the response status asynchronously to keep latency low.
		go func(statusCode int) {
			bgCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			s.fw.RecordResponse(bgCtx, ip, fp, statusCode)
		}(rw.status)
	})
}

// ─── statusCapture ────────────────────────────────────────────────────────────

// statusCapture wraps http.ResponseWriter and records the first status code
// written so the firewall can count error responses per IP.
type statusCapture struct {
	http.ResponseWriter
	status  int
	written bool
}

func (sc *statusCapture) WriteHeader(code int) {
	if !sc.written {
		sc.status = code
		sc.written = true
	}
	sc.ResponseWriter.WriteHeader(code)
}

func (sc *statusCapture) Write(b []byte) (int, error) {
	if !sc.written {
		sc.status = http.StatusOK
		sc.written = true
	}
	return sc.ResponseWriter.Write(b)
}

// Flush forwards flush calls to the underlying writer when supported.
func (sc *statusCapture) Flush() {
	if f, ok := sc.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// ─── TLS helpers ──────────────────────────────────────────────────────────────

func buildTLSConfig(lCfg config.ListenerConfig) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(lCfg.CertFile, lCfg.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("load cert/key (%s, %s): %w", lCfg.CertFile, lCfg.KeyFile, err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
		CurvePreferences: []tls.CurveID{
			tls.X25519,
			tls.CurveP256,
			tls.CurveP384,
		},
	}, nil
}
