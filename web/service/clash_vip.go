package service

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// ClashVIPUserKey separates the protocols and keeps raw credentials out of panel settings.
func ClashVIPUserKey(protocol, credential string) string {
	if credential == "" {
		return ""
	}
	fingerprint := sha256.Sum256([]byte(protocol + "\x00" + credential))
	return hex.EncodeToString(fingerprint[:])
}

// GetClashVIPEndpoint returns the endpoint and optional TLS SNI when VIP is enabled and the subscription is in scope.
func (s *SettingService) GetClashVIPEndpoint(protocol, credential string) (string, int, string) {
	if credential == "" || (protocol != "vmess" && protocol != "trojan") {
		return "", 0, ""
	}
	if enabled, err := s.getBool("clashVipEnabled"); err != nil || !enabled {
		return "", 0, ""
	}
	if allUsers, _ := s.getBool("clashVipAllUsers"); !allUsers {
		users, err := s.getString("clashVipUsers")
		if err != nil || !slices.Contains(strings.Split(users, ","), ClashVIPUserKey(protocol, credential)) {
			return "", 0, ""
		}
	}
	server, err := s.getString("clashVipServer")
	if err != nil || server == "" {
		return "", 0, ""
	}
	port, err := s.getInt("clashVipPort")
	if err != nil || port < 1 || port > 65535 {
		return "", 0, ""
	}
	sni, _ := s.getString("clashVipSni")
	return server, port, sni
}
