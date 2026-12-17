package store

import (
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"litehost/internal/protocol"
)

func TestBotSiteStored(t *testing.T) {
	s, _, _ := newStore(t)
	n, b := mkBot(t, s)
	n2, err := s.CreateNode("vps2", "hash2", false)
	if err != nil {
		t.Fatal(err)
	}
	var changes atomic.Int32
	s.OnBotsChanged(func() { changes.Add(1) })

	if got, _ := s.GetBot(b.ID); got.Site != (Site{}) {
		t.Fatalf("new bot has a site: %+v", got.Site)
	}
	site := Site{Enabled: true, Slug: "meusite", Port: 3000}
	if err := s.SetBotSite(b.ID, site); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetBot(b.ID); got.Site != site {
		t.Fatalf("site %+v", got.Site)
	}
	if changes.Load() != 1 {
		t.Fatalf("hook ran %d times", changes.Load())
	}
	if err := s.SetBotSite("zzzz9999", site); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown bot: %v", err)
	}

	// The slug is unique among all bots (enabled or not).
	other := Bot{ID: "efgh5678", Name: "outro", NodeID: n.ID, Language: protocol.LangNode, Entry: "index.js", MemoryMB: 128}
	if err := s.CreateBot(other); err != nil {
		t.Fatal(err)
	}
	if err := s.SetBotSite(other.ID, Site{Slug: "meusite", Port: 4000}); !errors.Is(err, ErrSlugTaken) {
		t.Fatalf("slug taken: %v", err)
	}
	// The port is unique among enabled sites of the same machine.
	if err := s.SetBotSite(other.ID, Site{Enabled: true, Slug: "outro", Port: 3000}); !errors.Is(err, ErrPortTaken) {
		t.Fatalf("port taken: %v", err)
	}
	if err := s.SetBotSite(other.ID, Site{Enabled: false, Slug: "outro", Port: 3000}); err != nil {
		t.Fatalf("a disabled site may share the port: %v", err)
	}
	if taken, err := s.SitePortTaken(n.ID, 3000, other.ID); err != nil || !taken {
		t.Fatalf("taken on n: %v %v", taken, err)
	}
	if taken, err := s.SitePortTaken(n.ID, 3000, b.ID); err != nil || taken {
		t.Fatalf("own port: %v %v", taken, err)
	}
	if taken, err := s.SitePortTaken(n2.ID, 3000, other.ID); err != nil || taken {
		t.Fatalf("other node: %v %v", taken, err)
	}

	sites, err := s.ListSites()
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 1 || sites[0] != (SiteEntry{BotID: b.ID, NodeID: n.ID, Slug: "meusite", Port: 3000}) {
		t.Fatalf("enabled sites %+v", sites)
	}

	// The registry is told about node switches and deletes too.
	before := changes.Load()
	if err := s.SetBotNode(b.ID, n2.ID, protocol.StatusInstalling); err != nil {
		t.Fatal(err)
	}
	if sites, _ := s.ListSites(); len(sites) != 1 || sites[0].NodeID != n2.ID {
		t.Fatalf("after move %+v", sites)
	}
	// UpdateBot (a settings PATCH) keeps the site.
	got, _ := s.GetBot(b.ID)
	got.Name = "renomeado"
	if err := s.UpdateBot(got); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetBot(b.ID); got.Site != site {
		t.Fatalf("site after UpdateBot %+v", got.Site)
	}
	if err := s.DeleteBot(b.ID); err != nil {
		t.Fatal(err)
	}
	if changes.Load()-before != 2 {
		t.Fatalf("hook ran %d times for move+delete", changes.Load()-before)
	}
	if sites, _ := s.ListSites(); len(sites) != 0 {
		t.Fatalf("after delete %+v", sites)
	}
	// The deleted bot's slug is free again.
	if err := s.SetBotSite(other.ID, Site{Enabled: true, Slug: "meusite", Port: 3000}); err != nil {
		t.Fatal(err)
	}
}

func TestAgentEnvInjectsSitePort(t *testing.T) {
	s, _, _ := newStore(t)
	_, b := mkBot(t, s)
	if err := s.SetEnv(b.ID, map[string]string{"TOKEN": "x", "PORT": "80"}); err != nil {
		t.Fatal(err)
	}
	env, err := s.AgentEnv(b)
	if err != nil || env["PORT"] != "80" || env["TOKEN"] != "x" {
		t.Fatalf("no site: %v %v", env, err)
	}
	b.Site = Site{Enabled: true, Slug: "x", Port: 3001}
	env, err = s.AgentEnv(b)
	if err != nil || env["PORT"] != "3001" || env["TOKEN"] != "x" || len(env) != 2 {
		t.Fatalf("site: %v %v", env, err)
	}
	if stored, _ := s.GetEnv(b.ID); stored["PORT"] != "80" {
		t.Fatalf("the user's own PORT is kept in the store: %v", stored)
	}
	b.Site.Enabled = false
	in := map[string]string{"A": "1"}
	if got := WithSitePort(in, b); !slices.Equal([]string{got["A"]}, []string{"1"}) || len(got) != 1 {
		t.Fatalf("disabled: %v", got)
	}
}
