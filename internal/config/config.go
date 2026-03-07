package config

import (
	"os"

	"gopkg.in/yaml.v3"
)

type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
}

type ListenerConfig struct {
	Port     int    `yaml:"port"`
	Upstream string `yaml:"upstream"`
	TLS      bool   `yaml:"tls"`
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

type StatusBanEntry struct {
	Codes              []int `yaml:"codes"`
	Threshold          int   `yaml:"threshold"`
	BanDurationSeconds int   `yaml:"ban_duration_seconds"`
}

type StatusBanConfig struct {
	Enabled       bool             `yaml:"enabled"`
	WindowSeconds int              `yaml:"window_seconds"`
	Bans          []StatusBanEntry `yaml:"bans"`
}

type MethodBanConfig struct {
	Enabled            bool     `yaml:"enabled"`
	BlockedMethods     []string `yaml:"blocked_methods"`
	BanDurationSeconds int      `yaml:"ban_duration_seconds"`
}

type SQLIConfig struct {
	Enabled            bool `yaml:"enabled"`
	BanDurationSeconds int  `yaml:"ban_duration_seconds"`
}

type PortScanConfig struct {
	Enabled            bool `yaml:"enabled"`
	PortThreshold      int  `yaml:"port_threshold"`
	WindowSeconds      int  `yaml:"window_seconds"`
	BanDurationSeconds int  `yaml:"ban_duration_seconds"`
}

type HeadersConfig struct {
	Enabled            bool     `yaml:"enabled"`
	RequiredHeaders    []string `yaml:"required_headers"`
	BanDurationSeconds int      `yaml:"ban_duration_seconds"`
}

type DDoSConfig struct {
	Enabled                  bool `yaml:"enabled"`
	IPRPSThreshold           int  `yaml:"ip_rps_threshold"`
	GlobalRPSThreshold       int  `yaml:"global_rps_threshold"`
	WindowSeconds            int  `yaml:"window_seconds"`
	EmergencyDurationSeconds int  `yaml:"emergency_duration_seconds"`
	IPBanDurationSeconds     int  `yaml:"ip_ban_duration_seconds"`
}

type TLSFingerprintConfig struct {
	Enabled            bool `yaml:"enabled"`
	BanDurationSeconds int  `yaml:"ban_duration_seconds"`
}

type RulesConfig struct {
	StatusBan StatusBanConfig `yaml:"status_ban"`
	MethodBan MethodBanConfig `yaml:"method_ban"`
	SQLI      SQLIConfig      `yaml:"sqli"`
	PortScan  PortScanConfig  `yaml:"port_scan"`
	Headers   HeadersConfig   `yaml:"headers"`
	DDoS      DDoSConfig      `yaml:"ddos"`
}

type Config struct {
	Redis          RedisConfig          `yaml:"redis"`
	Listeners      []ListenerConfig     `yaml:"listeners"`
	Rules          RulesConfig          `yaml:"rules"`
	TLSFingerprint TLSFingerprintConfig `yaml:"tls_fingerprint"`
	GoodIPs        []string             `yaml:"good_ips"`
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	cfg := &Config{}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}

	applyDefaults(cfg)
	return cfg, nil
}

func applyDefaults(cfg *Config) {
	if cfg.Redis.Addr == "" {
		cfg.Redis.Addr = "localhost:6379"
	}
	if cfg.Rules.StatusBan.WindowSeconds == 0 {
		cfg.Rules.StatusBan.WindowSeconds = 60
	}
	if cfg.Rules.DDoS.WindowSeconds == 0 {
		cfg.Rules.DDoS.WindowSeconds = 10
	}
	if cfg.Rules.DDoS.EmergencyDurationSeconds == 0 {
		cfg.Rules.DDoS.EmergencyDurationSeconds = 300
	}
	if cfg.Rules.DDoS.IPRPSThreshold == 0 {
		cfg.Rules.DDoS.IPRPSThreshold = 100
	}
	if cfg.Rules.DDoS.GlobalRPSThreshold == 0 {
		cfg.Rules.DDoS.GlobalRPSThreshold = 10000
	}
	if cfg.Rules.PortScan.WindowSeconds == 0 {
		cfg.Rules.PortScan.WindowSeconds = 30
	}
	if cfg.Rules.PortScan.PortThreshold == 0 {
		cfg.Rules.PortScan.PortThreshold = 3
	}
	if cfg.TLSFingerprint.BanDurationSeconds == 0 {
		cfg.TLSFingerprint.BanDurationSeconds = 86400
	}
}
