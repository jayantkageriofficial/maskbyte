// Package firewall implements all traffic inspection and ban rules.
package firewall

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"go_clok/internal/config"
	"go_clok/internal/store"
)

// ─── BlockReason ──────────────────────────────────────────────────────────────

// BlockReason is returned by firewall checks when a request or connection is
// denied. It implements the error interface so callers can use it directly.
type BlockReason struct {
	Rule    string
	Message string
}

func (b BlockReason) Error() string {
	return fmt.Sprintf("[%s] %s", b.Rule, b.Message)
}

// ─── SQL Injection Patterns ───────────────────────────────────────────────────

var rawSQLiPatterns = []string{
	`(?i)union[\s/\*]+select`,
	`(?i)select[\s/\*]+.*[\s/\*]+from`,
	`(?i)insert[\s/\*]+into`,
	`(?i)drop[\s/\*]+table`,
	`(?i)delete[\s/\*]+from`,
	`(?i)update[\s/\*]+.*[\s/\*]+set`,
	`(?i)exec[\s/\*]*\(`,
	`(?i)xp_cmdshell`,
	`(?i)\bor\b[\s]*1[\s]*=[\s]*1`,
	`(?i)'[\s]*or[\s]*'[\s]*'[\s]*=[\s]*'`,
	`(?i);[\s]*(drop|delete|insert|select|update)`,
	`(?i)cast[\s]*\(.*as[\s]+(int|varchar|char)`,
	`(?i)convert[\s]*\([\s]*(int|varchar|char)`,
	`(?i)benchmark[\s]*\(`,
	`(?i)sleep[\s]*\([\s]*\d`,
	`(?i)waitfor[\s]+delay`,
	`(?i)information_schema`,
	`(?i)load_file[\s]*\(`,
	`(?i)into[\s]+outfile`,
	`(?i)char[\s]*\([\s]*\d`,
	`(?i)0x[0-9a-f]{6,}`, // long hex literals (common in SQLi payloads)
}

// headers that are safe to skip during SQLi scanning (never contain payloads)
var safeHeaders = map[string]bool{
	"Accept":          true,
	"Accept-Encoding": true,
	"Accept-Language": true,
	"Cache-Control":   true,
	"Connection":      true,
	"Pragma":          true,
	"Upgrade-Insecure-Requests": true,
}

// ─── Firewall ─────────────────────────────────────────────────────────────────

// Firewall evaluates all security rules against connections and HTTP requests.
type Firewall struct {
	cfg          *config.Config
	store        *store.RedisStore
	sqliPatterns []*regexp.Regexp
}

// NewFirewall compiles all rule patterns and returns a ready-to-use Firewall.
func NewFirewall(cfg *config.Config, store *store.RedisStore) *Firewall {
	patterns := make([]*regexp.Regexp, 0, len(rawSQLiPatterns))
	for _, p := range rawSQLiPatterns {
		if re, err := regexp.Compile(p); err == nil {
			patterns = append(patterns, re)
		} else {
			log.Printf("[FIREWALL] failed to compile SQLi pattern %q: %v", p, err)
		}
	}
	return &Firewall{cfg: cfg, store: store, sqliPatterns: patterns}
}

// ─── Connection-Level Checks ──────────────────────────────────────────────────

// CheckConnection is called at the TCP layer, after optional TLS fingerprinting.
// It enforces IP bans, fingerprint bans, and port-scan detection.
func (f *Firewall) CheckConnection(ctx context.Context, ip, fingerprint string, port int) error {
	// IP ban
	if banned, reason, err := f.store.IsIPBanned(ctx, ip); err != nil {
		log.Printf("[FIREWALL] redis error (IP ban lookup %s): %v", ip, err)
	} else if banned {
		return BlockReason{Rule: "ip_ban", Message: fmt.Sprintf("IP %s is banned: %s", ip, reason)}
	}

	// TLS fingerprint ban
	if f.cfg.TLSFingerprint.Enabled && fingerprint != "" {
		if banned, reason, err := f.store.IsFingerprintBanned(ctx, fingerprint); err != nil {
			log.Printf("[FIREWALL] redis error (fingerprint ban lookup %s): %v", fingerprint, err)
		} else if banned {
			return BlockReason{
				Rule:    "fp_ban",
				Message: fmt.Sprintf("TLS fingerprint %s is banned: %s", fingerprint, reason),
			}
		}
	}

	// Port-scan detection
	if f.cfg.Rules.PortScan.Enabled {
		window := time.Duration(f.cfg.Rules.PortScan.WindowSeconds) * time.Second
		portCount, err := f.store.RecordPortAccess(ctx, ip, port, window)
		if err != nil {
			log.Printf("[FIREWALL] redis error (port scan record %s): %v", ip, err)
		} else if portCount > int64(f.cfg.Rules.PortScan.PortThreshold) {
			banDur := time.Duration(f.cfg.Rules.PortScan.BanDurationSeconds) * time.Second
			f.banIPAndFP(ctx, ip, fingerprint, "port_scan", banDur)
			return BlockReason{
				Rule:    "port_scan",
				Message: fmt.Sprintf("IP %s detected port scanning (%d distinct ports)", ip, portCount),
			}
		}
	}

	return nil
}

// ─── Request-Level Checks ─────────────────────────────────────────────────────

// CheckRequest is called for every HTTP request that passes the connection check.
// It enforces emergency mode, rate limits, method bans, header validation, and
// SQL injection detection.
func (f *Firewall) CheckRequest(ctx context.Context, ip, fingerprint string, req *http.Request) error {
	// ── DDoS / Rate Limit ─────────────────────────────────────────────────────
	if f.cfg.Rules.DDoS.Enabled {
		// Emergency-mode gate: only good IPs pass through
		if emergency, err := f.store.IsEmergencyMode(ctx); err != nil {
			log.Printf("[FIREWALL] redis error (emergency mode check): %v", err)
		} else if emergency {
			good, err := f.store.IsGoodIP(ctx, ip)
			if err != nil {
				log.Printf("[FIREWALL] redis error (good IP check %s): %v", ip, err)
			}
			if !good {
				return BlockReason{
					Rule:    "ddos_emergency",
					Message: "emergency mode active — only known-good IPs are allowed",
				}
			}
		}

		window := time.Duration(f.cfg.Rules.DDoS.WindowSeconds) * time.Second

		// Per-IP rate limit
		if ipReqs, err := f.store.IncrIPRequests(ctx, ip, window); err != nil {
			log.Printf("[FIREWALL] redis error (IP rate limit %s): %v", ip, err)
		} else if ipReqs > int64(f.cfg.Rules.DDoS.IPRPSThreshold) {
			banDur := time.Duration(f.cfg.Rules.DDoS.IPBanDurationSeconds) * time.Second
			f.banIPAndFP(ctx, ip, fingerprint, "rate_limit", banDur)
			return BlockReason{
				Rule:    "ddos_ip_ratelimit",
				Message: fmt.Sprintf("IP %s exceeded rate limit (%d reqs/window)", ip, ipReqs),
			}
		}

		// Global rate limit — triggers emergency mode but doesn't block this request
		if globalReqs, err := f.store.IncrGlobalRequests(ctx, window); err != nil {
			log.Printf("[FIREWALL] redis error (global rate limit): %v", err)
		} else if globalReqs > int64(f.cfg.Rules.DDoS.GlobalRPSThreshold) {
			emergencyDur := time.Duration(f.cfg.Rules.DDoS.EmergencyDurationSeconds) * time.Second
			if err := f.store.SetEmergencyMode(ctx, emergencyDur); err != nil {
				log.Printf("[FIREWALL] redis error (set emergency mode): %v", err)
			} else {
				log.Printf("[FIREWALL] ⚠  EMERGENCY MODE ACTIVATED (global reqs/window: %d)", globalReqs)
			}
		}
	}

	// ── HTTP Method ───────────────────────────────────────────────────────────
	if f.cfg.Rules.MethodBan.Enabled {
		for _, blocked := range f.cfg.Rules.MethodBan.BlockedMethods {
			if strings.EqualFold(req.Method, blocked) {
				banDur := time.Duration(f.cfg.Rules.MethodBan.BanDurationSeconds) * time.Second
				reason := "blocked_method:" + req.Method
				f.banIPAndFP(ctx, ip, fingerprint, reason, banDur)
				return BlockReason{
					Rule:    "method_ban",
					Message: fmt.Sprintf("HTTP method %q is blocked", req.Method),
				}
			}
		}
	}

	// ── Header Validation ─────────────────────────────────────────────────────
	if f.cfg.Rules.Headers.Enabled {
		for _, hdr := range f.cfg.Rules.Headers.RequiredHeaders {
			if req.Header.Get(hdr) == "" {
				banDur := time.Duration(f.cfg.Rules.Headers.BanDurationSeconds) * time.Second
				reason := "missing_header:" + hdr
				f.banIPAndFP(ctx, ip, fingerprint, reason, banDur)
				return BlockReason{
					Rule:    "header_missing",
					Message: fmt.Sprintf("required header %q is absent", hdr),
				}
			}
		}

		// Malformed Content-Length
		if cl := req.Header.Get("Content-Length"); cl != "" {
			var n int64
			if _, err := fmt.Sscan(cl, &n); err != nil || n < 0 {
				return BlockReason{
					Rule:    "header_malformed",
					Message: "malformed Content-Length header",
				}
			}
		}

		// Malformed Content-Type (must contain '/' if present)
		if ct := req.Header.Get("Content-Type"); ct != "" && !strings.Contains(ct, "/") {
			return BlockReason{
				Rule:    "header_malformed",
				Message: "malformed Content-Type header",
			}
		}
	}

	// ── SQL Injection ─────────────────────────────────────────────────────────
	if f.cfg.Rules.SQLI.Enabled {
		if f.detectSQLi(req) {
			banDur := time.Duration(f.cfg.Rules.SQLI.BanDurationSeconds) * time.Second
			f.banIPAndFP(ctx, ip, fingerprint, "sqli", banDur)
			return BlockReason{
				Rule:    "sqli",
				Message: "SQL injection pattern detected",
			}
		}
	}

	return nil
}

// detectSQLi scans URL, query parameters, select headers, and the request body
// for common SQL injection patterns.
func (f *Firewall) detectSQLi(req *http.Request) bool {
	if f.matchesSQLi(req.URL.Path) {
		return true
	}

	for _, vals := range req.URL.Query() {
		for _, v := range vals {
			if f.matchesSQLi(v) {
				return true
			}
		}
	}

	for name, vals := range req.Header {
		if safeHeaders[name] {
			continue
		}
		for _, v := range vals {
			if f.matchesSQLi(v) {
				return true
			}
		}
	}

	// Body — only for text-bearing content types, capped at 64 KiB
	ct := req.Header.Get("Content-Type")
	if req.Body != nil && isTextBody(ct) {
		body, _ := io.ReadAll(io.LimitReader(req.Body, 64<<10))
		req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(body)) // always restore
		if f.matchesSQLi(string(body)) {
			return true
		}
	}

	return false
}

func (f *Firewall) matchesSQLi(s string) bool {
	for _, re := range f.sqliPatterns {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

func isTextBody(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "application/x-www-form-urlencoded") ||
		strings.Contains(ct, "application/json") ||
		strings.HasPrefix(ct, "text/")
}

// ─── Response Tracking ────────────────────────────────────────────────────────

// RecordResponse is called after the upstream response is received. It increments
// per-IP status-code counters and bans if thresholds are exceeded.
func (f *Firewall) RecordResponse(ctx context.Context, ip, fingerprint string, statusCode int) {
	if !f.cfg.Rules.StatusBan.Enabled {
		return
	}

	window := time.Duration(f.cfg.Rules.StatusBan.WindowSeconds) * time.Second

	for _, entry := range f.cfg.Rules.StatusBan.Bans {
		for _, code := range entry.Codes {
			if statusCode != code {
				continue
			}
			count, err := f.store.IncrStatusCode(ctx, ip, code, window)
			if err != nil {
				log.Printf("[FIREWALL] redis error (status code counter %s %d): %v", ip, code, err)
				continue
			}
			if count >= int64(entry.Threshold) {
				banDur := time.Duration(entry.BanDurationSeconds) * time.Second
				reason := fmt.Sprintf("status_%d", code)
				f.banIPAndFP(ctx, ip, fingerprint, reason, banDur)
				log.Printf("[FIREWALL] Banned %s for %d× HTTP %d (threshold %d)",
					ip, count, code, entry.Threshold)
			}
		}
	}
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

// banIPAndFP atomically bans both the IP and its TLS fingerprint (if enabled).
func (f *Firewall) banIPAndFP(ctx context.Context, ip, fingerprint, reason string, duration time.Duration) {
	if err := f.store.BanIP(ctx, ip, reason, duration); err != nil {
		log.Printf("[FIREWALL] redis error (ban IP %s): %v", ip, err)
	}
	if f.cfg.TLSFingerprint.Enabled && fingerprint != "" {
		fpDur := time.Duration(f.cfg.TLSFingerprint.BanDurationSeconds) * time.Second
		if err := f.store.BanFingerprint(ctx, fingerprint, reason, fpDur); err != nil {
			log.Printf("[FIREWALL] redis error (ban fingerprint %s): %v", fingerprint, err)
		}
	}
}
