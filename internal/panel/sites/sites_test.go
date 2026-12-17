package sites_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"litehost/internal/panel/secret"
	"litehost/internal/panel/sites"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

const domain = "litehost.example.test"

func newStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	box, err := secret.LoadOrCreateKey(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "panel.db"), box)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func addBot(t *testing.T, st *store.Store, id, nodeID string, site store.Site) {
	t.Helper()
	if err := st.CreateBot(store.Bot{ID: id, Name: "bot " + id, NodeID: nodeID, Language: protocol.LangNode,
		Entry: "index.js", MemoryMB: 128, Enabled: true, Status: protocol.StatusRunning}); err != nil {
		t.Fatal(err)
	}
	if site != (store.Site{}) {
		if err := st.SetBotSite(id, site); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSiteSlugValidation(t *testing.T) {
	ok := []string{"a", "0", "meu-bot", "bot2", "a1-b2-c3", "abcdefghijklmnopqrstuvwxyz012345"} // 32 chars
	for _, s := range ok {
		if msg := sites.CheckSlug(s); msg != "" {
			t.Errorf("%q refused: %s", s, msg)
		}
	}
	bad := map[string]string{
		"":                                  "Escolha o endereço do site.",
		"-bot":                              sites.MsgSlugFormat,
		"bot-":                              sites.MsgSlugFormat,
		"Bot":                               sites.MsgSlugFormat,
		"meu_bot":                           sites.MsgSlugFormat,
		"meu.bot":                           sites.MsgSlugFormat,
		"meu bot":                           sites.MsgSlugFormat,
		"ação":                              sites.MsgSlugFormat,
		"abcdefghijklmnopqrstuvwxyz0123456": sites.MsgSlugFormat, // 33 chars
		"www":                               sites.MsgSlugReserved,
		"api":                               sites.MsgSlugReserved,
		"painel":                            sites.MsgSlugReserved,
		"admin":                             sites.MsgSlugReserved,
		"mail":                              sites.MsgSlugReserved,
	}
	for s, want := range bad {
		if got := sites.CheckSlug(s); got != want {
			t.Errorf("%q: got %q, want %q", s, got, want)
		}
	}
}

func TestHostPolicyAllowsEnabledSlugsOnly(t *testing.T) {
	st := newStore(t)
	n1, _ := st.CreateNode("vps1", "h1", false)
	addBot(t, st, "bot00001", n1.ID, store.Site{Enabled: true, Slug: "ligado", Port: 3000})
	addBot(t, st, "bot00002", n1.ID, store.Site{Enabled: false, Slug: "desligado", Port: 3001})
	reg, err := sites.NewRegistry(st)
	if err != nil {
		t.Fatal(err)
	}
	policy := reg.HostPolicy(domain)
	ctx := context.Background()
	allowed := []string{domain, "ligado." + domain, "LIGADO." + domain}
	denied := []string{"desligado." + domain, "nenhum." + domain, "a.ligado." + domain, "www." + domain,
		"ligado.outro.test", "outro.test", "", "." + domain, "ligado" + domain, "ligado." + domain + ".evil.test"}
	for _, h := range allowed {
		if err := policy(ctx, h); err != nil {
			t.Errorf("%q denied: %v", h, err)
		}
	}
	for _, h := range denied {
		if err := policy(ctx, h); err == nil {
			t.Errorf("%q allowed", h)
		}
	}

	// Saving a site updates the registry at once (no reload by hand, no DB read per handshake).
	if err := st.SetBotSite("bot00002", store.Site{Enabled: true, Slug: "desligado", Port: 3001}); err != nil {
		t.Fatal(err)
	}
	if err := policy(ctx, "desligado."+domain); err != nil {
		t.Fatalf("enabled slug denied: %v", err)
	}
	if err := st.SetBotSite("bot00001", store.Site{Enabled: false, Slug: "ligado", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	if err := policy(ctx, "ligado."+domain); err == nil {
		t.Fatal("disabled slug still allowed")
	}
	if err := st.DeleteBot("bot00002"); err != nil {
		t.Fatal(err)
	}
	if err := policy(ctx, "desligado."+domain); err == nil {
		t.Fatal("deleted bot's slug still allowed")
	}
	if _, _, _, ok := reg.Lookup("desligado"); ok {
		t.Fatal("deleted bot still routed")
	}
}

func TestRegistryFollowsNodeSwitch(t *testing.T) {
	st := newStore(t)
	n1, _ := st.CreateNode("vps1", "h1", false)
	n2, _ := st.CreateNode("vps2", "h2", false)
	addBot(t, st, "bot00001", n1.ID, store.Site{Enabled: true, Slug: "site", Port: 3000})
	reg, err := sites.NewRegistry(st)
	if err != nil {
		t.Fatal(err)
	}
	if bot, node, port, ok := reg.Lookup("site"); !ok || bot != "bot00001" || node != n1.ID || port != 3000 {
		t.Fatalf("lookup %v %v %v %v", bot, node, port, ok)
	}
	if err := st.SetBotNode("bot00001", n2.ID, protocol.StatusInstalling); err != nil {
		t.Fatal(err)
	}
	if _, node, _, _ := reg.Lookup("site"); node != n2.ID {
		t.Fatalf("after the move the site still points at %s", node)
	}
}

func TestSlugOf(t *testing.T) {
	cases := []struct {
		host, slug string
		ok         bool
	}{
		{"meubot." + domain, "meubot", true},
		{"MeuBot." + strings.ToUpper(domain), "meubot", true},
		{"meubot." + domain + ".", "meubot", true},
		{"meubot." + domain + ".:443", "meubot", true},
		{"meubot." + domain + ":8080", "meubot", true},
		{"a.b." + domain, "a.b", true},
		{domain, "", false},
		{domain + ".", "", false},
		{"." + domain, "", false},
		{"meubot.outro.test", "", false},
		{"meubot" + domain, "", false},
	}
	for _, c := range cases {
		if slug, ok := sites.SlugOf(c.host, domain); slug != c.slug || ok != c.ok {
			t.Errorf("%q: %q %v", c.host, slug, ok)
		}
	}
}
