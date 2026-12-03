package sub

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/web/service"
)

func TestClashVIPSubscription(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "vip.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })

	const vmessID = "fd34b6c0-3011-48c9-8b8c-9d8f9f3848f4"
	const otherID = "ebdd4e8c-8c09-4e6c-9d9a-c00dd27aca2f"
	const trojanPassword = `fake,#{}: "password"`
	const upstream = "xcdn.example.com"
	db := database.GetDB()
	for _, tc := range []struct {
		protocol model.Protocol
		remark   string
		path     string
		clients  []model.Client
	}{
		{model.VMESS, "线路A", "/rn", []model.Client{{ID: vmessID}, {ID: otherID}}},
		{model.VMESS, "线路B", "/sc", []model.Client{{ID: vmessID}}},
		{model.Trojan, "线路C", "/tr", []model.Client{{Password: trojanPassword}}},
		{model.Trojan, "线路D", "/same", []model.Client{{Password: vmessID}}},
	} {
		settings, err := json.Marshal(map[string]any{"clients": tc.clients})
		if err != nil {
			t.Fatal(err)
		}
		inbound := model.Inbound{Protocol: tc.protocol, Tag: tc.remark, Remark: tc.remark, Settings: string(settings),
			StreamSettings: `{"network":"ws","wsSettings":{"path":"` + tc.path + `"}}`}
		if err := db.Create(&inbound).Error; err != nil {
			t.Fatal(err)
		}
	}

	s := NewClashService()
	get := func(uuid, password string) ClashConfig {
		t.Helper()
		config, err := s.GenerateClashConfig(uuid, password, "example.com", 2, "cdn", "https://example.com", 2096, "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		var decoded ClashConfig
		if err := yaml.Unmarshal([]byte(config.ToYAML()), &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	vipNodes := func(c ClashConfig) []ClashProxy {
		var nodes []ClashProxy
		for _, p := range c.Proxies {
			if strings.HasSuffix(p.Name, " 💎 VIP线路") {
				nodes = append(nodes, p)
			}
		}
		return nodes
	}
	settings := new(service.SettingService)
	all, err := settings.GetAllSetting()
	if err != nil {
		t.Fatal(err)
	}
	if all.ClashVIPEnabled || all.ClashVIPAllUsers || all.ClashVIPSNI != "" {
		t.Fatal("VIP and all-users mode must be disabled with no SNI override by default")
	}
	all.ClashVIPUsers = service.ClashVIPUserKey("vmess", vmessID) + "," + service.ClashVIPUserKey("trojan", trojanPassword)
	all.ClashVIPServer = "vip.example.com"
	all.ClashVIPPort = 13570
	save := func() {
		t.Helper()
		if err := settings.UpdateAllSetting(all); err != nil {
			t.Fatal(err)
		}
	}
	save()
	beforeVIP := get(vmessID, "")
	if nodes := vipNodes(beforeVIP); len(nodes) != 0 {
		t.Fatal("disabled VIP must not generate nodes even for selected users")
	}
	all.ClashVIPEnabled = true
	for _, invalid := range []string{"https://vip.example.com", "vip.example.com:13570", ""} {
		all.ClashVIPServer = invalid
		if err := settings.UpdateAllSetting(all); err == nil {
			t.Fatalf("saved invalid VIP server %q", invalid)
		}
	}
	all.ClashVIPServer = "vip.example.com"
	all.ClashVIPPort = 65536
	if err := settings.UpdateAllSetting(all); err == nil {
		t.Fatal("saved invalid VIP port")
	}
	all.ClashVIPPort = 13570
	save()

	check := func(config ClashConfig, wantPaths map[string]string, protocol, credential, wantSNI string) {
		t.Helper()
		nodes := vipNodes(config)
		if len(nodes) != len(wantPaths) {
			t.Fatalf("expected %d VIP nodes, got %d", len(wantPaths), len(nodes))
		}
		for _, p := range nodes {
			if p.Type != protocol || p.Server != "vip.example.com" || p.Port != 13570 || p.Network != "ws" ||
				p.WSOptions == nil || p.WSOptions.Path != wantPaths[p.Name] || p.WSOptions.Headers["Host"] != upstream {
				t.Fatalf("unexpected VIP endpoint or WebSocket settings: %s", p.Name)
			}
			if protocol == "vmess" && (p.UUID != credential || !p.TLS || p.ServerName != wantSNI) {
				t.Fatalf("VMess UUID or TLS changed for %s", p.Name)
			}
			if protocol == "trojan" && (p.Password != credential || p.SNI != wantSNI || !p.SkipCertVerify) {
				t.Fatalf("Trojan password or TLS changed for %s", p.Name)
			}
			if config.ProxyGroups[0].Type != "select" || !slices.Contains(config.ProxyGroups[0].Proxies, p.Name) {
				t.Fatalf("manual selection missing %s", p.Name)
			}
			for _, group := range config.ProxyGroups[1:] {
				if slices.Contains(group.Proxies, p.Name) {
					t.Fatalf("%s leaked into group %s", p.Name, group.Name)
				}
			}
		}
	}
	vmess := get(vmessID, "")
	existingChoices := beforeVIP.ProxyGroups[0].Proxies
	if got := vmess.ProxyGroups[0].Proxies; len(got) < len(existingChoices) || !slices.Equal(got[:len(existingChoices)], existingChoices) {
		t.Fatal("VIP changed the existing manual selection order")
	}
	check(vmess, map[string]string{"线路A 💎 VIP线路": "/rn", "线路B 💎 VIP线路": "/sc"}, "vmess", vmessID, upstream)
	for _, p := range vmess.Proxies {
		if !strings.HasSuffix(p.Name, " 💎 VIP线路") && (p.Port != 443 || p.ServerName != "" || p.WSOptions.Headers["Host"] != "") {
			t.Fatal("ordinary CDN settings changed")
		}
	}
	check(get("", trojanPassword), map[string]string{"线路C 💎 VIP线路": "/tr"}, "trojan", trojanPassword, upstream)
	if len(vipNodes(get(otherID, ""))) != 0 || len(vipNodes(get("", vmessID))) != 0 {
		t.Fatal("VIP must require an exact protocol and credential match")
	}

	all.ClashVIPAllUsers = true
	save()
	persisted, err := settings.GetAllSetting()
	if err != nil || !persisted.ClashVIPAllUsers || persisted.ClashVIPUsers != all.ClashVIPUsers {
		t.Fatalf("all-users mode or original selection not retained: %v", err)
	}
	check(get(otherID, ""), map[string]string{"线路A 💎 VIP线路": "/rn"}, "vmess", otherID, upstream)
	check(get("", vmessID), map[string]string{"线路D 💎 VIP线路": "/same"}, "trojan", vmessID, upstream)
	if _, err := s.GenerateClashConfig("unknown-uuid", "", "example.com", 2, "cdn", "https://example.com", 2096, "", "", ""); err == nil {
		t.Fatal("all-users mode must not allow unknown credentials")
	}

	all.ClashVIPEnabled = false
	save()
	if len(vipNodes(get(otherID, ""))) != 0 || len(vipNodes(get("", trojanPassword))) != 0 {
		t.Fatal("VIP master switch must override all-users mode")
	}
	all.ClashVIPEnabled = true
	all.ClashVIPAllUsers = false
	save()
	if len(vipNodes(get(otherID, ""))) != 0 || len(vipNodes(get("", vmessID))) != 0 {
		t.Fatal("disabling all-users mode must restore the selection")
	}
	check(get("", trojanPassword), map[string]string{"线路C 💎 VIP线路": "/tr"}, "trojan", trojanPassword, upstream)

	all.ClashXcdnEnabled = true
	save()
	vmess = get(vmessID, "")
	check(vmess, map[string]string{"线路A 💎 VIP线路": "/rn", "线路B 💎 VIP线路": "/sc"}, "vmess", vmessID, upstream)
	if !slices.Contains(vmess.ProxyGroups[0].Proxies, "线路A ⚡ 三网优选") {
		t.Fatal("VIP must coexist with the existing xcdn nodes")
	}

	for _, invalid := range []string{"https://tls.example.com", "tls.example.com:443", "tls.example.com/ws", "*.example.com", "192.0.2.1", "2001:db8::1", "."} {
		all.ClashVIPSNI = invalid
		if err := settings.UpdateAllSetting(all); err == nil {
			t.Fatalf("saved invalid VIP SNI %q", invalid)
		}
	}
	const customSNI = "tls.example.com"
	all.ClashVIPSNI = " TLS.Example.COM. "
	save()
	persisted, err = settings.GetAllSetting()
	if err != nil || persisted.ClashVIPSNI != customSNI {
		t.Fatalf("VIP SNI not normalized and persisted: %v", err)
	}
	vmess = get(vmessID, "")
	check(vmess, map[string]string{"线路A 💎 VIP线路": "/rn", "线路B 💎 VIP线路": "/sc"}, "vmess", vmessID, customSNI)
	check(get("", trojanPassword), map[string]string{"线路C 💎 VIP线路": "/tr"}, "trojan", trojanPassword, customSNI)
	for _, p := range vmess.Proxies {
		if !strings.HasSuffix(p.Name, " 💎 VIP线路") && (p.ServerName == customSNI || p.WSOptions.Headers["Host"] == customSNI) {
			t.Fatal("VIP SNI override changed non-VIP nodes")
		}
	}
	all.ClashVIPSNI = ""
	save()
	check(get("", trojanPassword), map[string]string{"线路C 💎 VIP线路": "/tr"}, "trojan", trojanPassword, upstream)
}
