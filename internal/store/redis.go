package store

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"go_clok/internal/config"
)

// RedisStore handles all firewall state backed by Redis.
type RedisStore struct {
	client *redis.Client
}

func NewRedisClient(cfg config.RedisConfig) (*RedisStore, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("redis ping failed: %w", err)
	}

	return &RedisStore{client: client}, nil
}

func (s *RedisStore) Close() error {
	return s.client.Close()
}

// ─── IP Ban ───────────────────────────────────────────────────────────────────

func (s *RedisStore) BanIP(ctx context.Context, ip, reason string, duration time.Duration) error {
	return s.client.Set(ctx, "ban:ip:"+ip, reason, duration).Err()
}

func (s *RedisStore) IsIPBanned(ctx context.Context, ip string) (banned bool, reason string, err error) {
	reason, err = s.client.Get(ctx, "ban:ip:"+ip).Result()
	if err == redis.Nil {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, reason, nil
}

func (s *RedisStore) UnbanIP(ctx context.Context, ip string) error {
	return s.client.Del(ctx, "ban:ip:"+ip).Err()
}

// ─── TLS Fingerprint Ban ──────────────────────────────────────────────────────

func (s *RedisStore) BanFingerprint(ctx context.Context, fp, reason string, duration time.Duration) error {
	if fp == "" {
		return nil
	}
	return s.client.Set(ctx, "ban:fp:"+fp, reason, duration).Err()
}

func (s *RedisStore) IsFingerprintBanned(ctx context.Context, fp string) (banned bool, reason string, err error) {
	if fp == "" {
		return false, "", nil
	}
	reason, err = s.client.Get(ctx, "ban:fp:"+fp).Result()
	if err == redis.Nil {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, reason, nil
}

// ─── Good IPs ─────────────────────────────────────────────────────────────────

func (s *RedisStore) AddGoodIP(ctx context.Context, ip string) error {
	return s.client.SAdd(ctx, "goodips", ip).Err()
}

func (s *RedisStore) IsGoodIP(ctx context.Context, ip string) (bool, error) {
	return s.client.SIsMember(ctx, "goodips", ip).Result()
}

// ─── Status Code Counters (tumbling window via time-bucketed keys) ────────────

// IncrStatusCode increments the per-IP counter for the given HTTP status code
// and returns the new count within the current time bucket.
func (s *RedisStore) IncrStatusCode(ctx context.Context, ip string, code int, window time.Duration) (int64, error) {
	bucket := time.Now().Truncate(window).Unix()
	key := fmt.Sprintf("cnt:status:%s:%d:%d", ip, code, bucket)

	pipe := s.client.Pipeline()
	incrCmd := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, window+time.Second)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incrCmd.Val(), nil
}

// ─── Port Scan Detection ──────────────────────────────────────────────────────

// portScanScript atomically adds a port to the IP's port set and sets expiry
// only on the first insertion, returning the current distinct port count.
var portScanScript = redis.NewScript(`
local existed = redis.call('EXISTS', KEYS[1])
redis.call('SADD', KEYS[1], ARGV[1])
if existed == 0 then
    redis.call('EXPIRE', KEYS[1], ARGV[2])
end
return redis.call('SCARD', KEYS[1])
`)

// RecordPortAccess records that ip accessed port and returns the number of
// distinct ports accessed within the tracking window.
func (s *RedisStore) RecordPortAccess(ctx context.Context, ip string, port int, window time.Duration) (int64, error) {
	key := fmt.Sprintf("scan:ports:%s", ip)
	return portScanScript.Run(ctx, s.client,
		[]string{key},
		fmt.Sprintf("%d", port),
		int(window.Seconds()),
	).Int64()
}

// ─── Rate Limiting (tumbling window via time-bucketed keys) ──────────────────

// IncrIPRequests increments the per-IP request counter for the current window
// and returns the new count.
func (s *RedisStore) IncrIPRequests(ctx context.Context, ip string, window time.Duration) (int64, error) {
	bucket := time.Now().Truncate(window).Unix()
	key := fmt.Sprintf("ratelimit:ip:%s:%d", ip, bucket)

	pipe := s.client.Pipeline()
	incrCmd := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, window+time.Second)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incrCmd.Val(), nil
}

// IncrGlobalRequests increments the global request counter and returns the
// new count for the current window.
func (s *RedisStore) IncrGlobalRequests(ctx context.Context, window time.Duration) (int64, error) {
	bucket := time.Now().Truncate(window).Unix()
	key := fmt.Sprintf("ratelimit:global:%d", bucket)

	pipe := s.client.Pipeline()
	incrCmd := pipe.Incr(ctx, key)
	pipe.ExpireNX(ctx, key, window+time.Second)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}
	return incrCmd.Val(), nil
}

// ─── Emergency Mode ───────────────────────────────────────────────────────────

func (s *RedisStore) SetEmergencyMode(ctx context.Context, duration time.Duration) error {
	return s.client.Set(ctx, "emergency:active", "1", duration).Err()
}

func (s *RedisStore) IsEmergencyMode(ctx context.Context) (bool, error) {
	n, err := s.client.Exists(ctx, "emergency:active").Result()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *RedisStore) ClearEmergencyMode(ctx context.Context) error {
	return s.client.Del(ctx, "emergency:active").Err()
}
