package config

import (
	"crypto/subtle"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Identity represents an authenticated caller resolved from an API key.
type Identity struct {
	UserID string
	Role   string
}

// Config holds runtime configuration for the Go API gateway.
type Config struct {
	ListenAddr         string
	UpstreamURL        *url.URL
	InternalSecret     string
	APIKeys            map[string]Identity
	RequireAuth        bool
	RateLimitRPS       float64
	RateLimitBurst     int
	RedisAddr          string
	RedisPassword      string
	MaxBodyBytes       int64
	UpstreamTimeout    time.Duration
	CBFailureThreshold int
	CBOpenDuration     time.Duration
	AllowedOrigins     []string
}

// LoadFromEnv constructs a validated Config from environment variables.
func LoadFromEnv() (*Config, error) {
	upstreamRaw := envOrDefault("RAG_UPSTREAM_URL", "http://localhost:8000")
	upstreamURL, err := url.Parse(upstreamRaw)
	if err != nil {
		return nil, err
	}

	keys := parseAPIKeys(os.Getenv("GATEWAY_API_KEYS"))
	requireAuth := envBool("GATEWAY_REQUIRE_AUTH", len(keys) > 0)

	origins := splitCSV(envOrDefault("GATEWAY_CORS_ORIGINS", "http://localhost:3000,http://localhost:8080"))

	return &Config{
		ListenAddr:         envOrDefault("GATEWAY_LISTEN_ADDR", ":8080"),
		UpstreamURL:        upstreamURL,
		InternalSecret:     strings.TrimSpace(os.Getenv("INTERNAL_GATEWAY_SECRET")),
		APIKeys:            keys,
		RequireAuth:        requireAuth,
		RateLimitRPS:       envFloat("GATEWAY_RATE_LIMIT_RPS", 10.0),
		RateLimitBurst:     envInt("GATEWAY_RATE_LIMIT_BURST", 20),
		RedisAddr:          strings.TrimSpace(os.Getenv("REDIS_ADDR")),
		RedisPassword:      os.Getenv("REDIS_PASSWORD"),
		MaxBodyBytes:       envInt64("GATEWAY_MAX_BODY_BYTES", 25*1024*1024),
		UpstreamTimeout:    time.Duration(envInt("GATEWAY_UPSTREAM_TIMEOUT_SEC", 60)) * time.Second,
		CBFailureThreshold: envInt("GATEWAY_CB_FAILURES", 5),
		CBOpenDuration:     time.Duration(envInt("GATEWAY_CB_OPEN_SEC", 15)) * time.Second,
		AllowedOrigins:     origins,
	}, nil
}

// LookupKey finds the Identity for token using constant-time key comparison.
func (c *Config) LookupKey(token string) (Identity, bool) {
	if token == "" || len(c.APIKeys) == 0 {
		return Identity{}, false
	}
	var matched Identity
	found := false
	tb := []byte(token)
	for k, id := range c.APIKeys {
		if subtle.ConstantTimeCompare(tb, []byte(k)) == 1 {
			matched = id
			found = true
		}
	}
	return matched, found
}

// parseAPIKeys parses entries of the form "key:user_id:role,key2:user2:admin".
func parseAPIKeys(raw string) map[string]Identity {
	res := make(map[string]Identity)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, ":")
		key := strings.TrimSpace(parts[0])
		if key == "" {
			continue
		}
		userID := "default_user"
		role := "user"
		if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
			userID = strings.TrimSpace(parts[1])
		}
		if len(parts) >= 3 && strings.TrimSpace(parts[2]) != "" {
			role = strings.ToLower(strings.TrimSpace(parts[2]))
		}
		res[key] = Identity{UserID: userID, Role: role}
	}
	return res
}

func splitCSV(raw string) []string {
	var out []string
	for _, item := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func envOrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envBool(key string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func envInt64(key string, def int64) int64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func envFloat(key string, def float64) float64 {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 {
		return def
	}
	return f
}
