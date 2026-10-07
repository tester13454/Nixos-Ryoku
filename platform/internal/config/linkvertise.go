package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type LinkvertiseConfig struct {
	Enabled          bool
	APIKey           string
	VerifyURL        string
	BaseURL          string
	CallbackSecret   string
	MinDwellSecs     int
	SessionTTL       time.Duration
	PowBits          int
	PowBitsFast      int
	FastLandingSecs  int
	RequireHash      bool
	LandDwellSecs    int
	PowAttemptsMax   int
	RateLimitHour    int
	RateLimitDay     int
	AllowedCountries []string
	CoinPacks        []LinkvertiseCoinPack
	AnubisEnabled    bool
	AnubisEndpoint   string
}

type LinkvertiseCoinPack struct {
	ID       string `json:"id"`
	Coins    int64  `json:"coins"`
	LVLinkID string `json:"lvLinkId"`
	Label    string `json:"label"`
	MinAds   int    `json:"minAds"`
}

func loadLinkvertiseConfig() LinkvertiseConfig {
	packs := []LinkvertiseCoinPack{
		{ID: "pack_20", Coins: 20, LVLinkID: getEnv("PLATFORM_LV_PACK_20_LINK", "9959415/hIU8NBYlLqCq"), Label: "Complete the link to earn 20 coins", MinAds: 1},
	}

	allowedCountries := []string{}
	if v := os.Getenv("PLATFORM_LV_ALLOWED_COUNTRIES"); v != "" {
		for _, c := range strings.Split(v, ",") {
			if c = strings.TrimSpace(c); c != "" {
				allowedCountries = append(allowedCountries, strings.ToUpper(c))
			}
		}
	}

	return LinkvertiseConfig{
		Enabled:          getEnvBool("PLATFORM_LV_ENABLED", false),
		APIKey:           secretFrom("PLATFORM_LV_API_KEY_FILE", "PLATFORM_LV_API_KEY"),
		VerifyURL:        getEnv("PLATFORM_LV_VERIFY_URL", "https://publisher.linkvertise.com/api/v1/anti_bypassing"),
		BaseURL:          getEnv("PLATFORM_LV_BASE_URL", "https://linkvertise.com"),
		CallbackSecret:   secretFrom("PLATFORM_LV_CALLBACK_SECRET_FILE", "PLATFORM_LV_CALLBACK_SECRET"),
		MinDwellSecs:     getEnvInt("PLATFORM_LV_MIN_DWELL", 30),
		SessionTTL:       time.Duration(getEnvInt("PLATFORM_LV_SESSION_TTL_MIN", 10)) * time.Minute,
		PowBits:          getEnvInt("PLATFORM_LV_POW_BITS", 21),
		PowBitsFast:      getEnvInt("PLATFORM_LV_POW_BITS_FAST", 24),
		FastLandingSecs:  getEnvInt("PLATFORM_LV_FAST_LANDING_SECS", 15),
		// RequireHash disables the proof-of-work fallback: credit requires a
		// Linkvertise anti-bypass hash verified against their API. Only
		// enable once the auth token is configured, otherwise NOTHING can
		// ever credit (fail closed by design).
		RequireHash:      getEnvBool("PLATFORM_LV_REQUIRE_HASH", false),
		LandDwellSecs:    getEnvInt("PLATFORM_LV_LAND_DWELL", 20),
		PowAttemptsMax:   getEnvInt("PLATFORM_LV_POW_ATTEMPTS", 10),
		RateLimitHour:    getEnvInt("PLATFORM_LV_RATE_HOUR", 3),
		RateLimitDay:     getEnvInt("PLATFORM_LV_RATE_DAY", 10),
		AllowedCountries: allowedCountries,
		CoinPacks:        packs,
		AnubisEnabled:    getEnvBool("PLATFORM_LV_ANUBIS_ENABLED", false),
		AnubisEndpoint:   getEnv("PLATFORM_LV_ANUBIS_ENDPOINT", "http://127.0.0.1:8092"),
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		return v == "1" || v == "true" || v == "True"
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return fallback
}