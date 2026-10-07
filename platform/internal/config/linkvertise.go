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
	BaseURL          string
	CallbackSecret   string
	MinDwellSecs     int
	SessionTTL       time.Duration
	RateLimitHour    int
	RateLimitDay     int
	AllowedCountries []string
	CoinPacks        []LinkvertiseCoinPack
	AnubisEnabled    bool
	AnubisEndpoint   string
}

type LinkvertiseCoinPack struct {
	ID       string
	Coins    int64
	LVLinkID string
	Label    string
	MinAds   int
}

func loadLinkvertiseConfig() LinkvertiseConfig {
	packs := []LinkvertiseCoinPack{
		{ID: "pack_100", Coins: 100, LVLinkID: getEnv("PLATFORM_LV_PACK_100_LINK", "lv_pack_100"), Label: "Watch 2 ads for 100 coins", MinAds: 2},
		{ID: "pack_550", Coins: 550, LVLinkID: getEnv("PLATFORM_LV_PACK_550_LINK", "lv_pack_550"), Label: "Watch 5 ads for 550 coins", MinAds: 5},
		{ID: "pack_1500", Coins: 1500, LVLinkID: getEnv("PLATFORM_LV_PACK_1500_LINK", "lv_pack_1500"), Label: "Watch 10 ads for 1500 coins", MinAds: 10},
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
		APIKey:           getEnv("PLATFORM_LV_API_KEY", ""),
		BaseURL:          getEnv("PLATFORM_LV_BASE_URL", "https://linkvertise.com"),
		CallbackSecret:   getEnv("PLATFORM_LV_CALLBACK_SECRET", ""),
		MinDwellSecs:     getEnvInt("PLATFORM_LV_MIN_DWELL", 30),
		SessionTTL:       time.Duration(getEnvInt("PLATFORM_LV_SESSION_TTL_MIN", 10)) * time.Minute,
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