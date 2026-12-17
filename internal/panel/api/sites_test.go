package api_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"litehost/internal/panel/api"
	"litehost/internal/panel/store"
	"litehost/internal/protocol"
)

type siteView struct {
	Enabled bool   `json:"enabled"`
	Slug    string `json:"slug"`
	Port    int    `json:"port"`
	URL     string `json:"url"`
	Prefix  string `json:"prefix"`
	Suffix  string `json:"suffix"`
}

type siteResp struct {
	Site          siteView `json:"site"`
	RestartNeeded bool     `json:"restartNeeded"`
}

// envRecorder answers every command and keeps the set-env requests.
type envRecorder struct {
	mu   sync.Mutex
	sets []protocol.SetEnvReq
}

func (e *envRecorder) handle(env protocol.Envelope) (any, error) {
	if env.Type == protocol.TypeSetEnv {
		var req protocol.SetEnvReq
		if err := env.Decode(&req); err != nil {
			return nil, err
		}
		e.mu.Lock()
		e.sets = append(e.sets, req)
		e.mu.Unlock()
	}
	return struct{}{}, nil
}

func (e *envRecorder) take() []protocol.SetEnvReq {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.sets
	e.sets = nil
	return out
}

func siteSetup(t *testing.T) *fixture {
	return setupWith(t, 1<<20, func(c *api.Config) { c.SiteDomain = "litehost.example.test" })
}

func TestSiteSlugValidation(t *testing.T) {
	f := siteSetup(t)
	rec := &envRecorder{}
	f.agentWith(f.node.ID, f.token, protocol.Hello{TotalMB: 1004}, rec.handle)
	f.addBot("abcd1234", f.node.ID)
	f.login()
	put := func(body any) resp { return f.doJSON("PUT", "/api/bots/abcd1234/site", body) }
	bad := []struct {
		body any
		msg  string
	}{
		{map[string]any{"enabled": true, "slug": "", "port": 3000}, "Escolha o endereço do site."},
		{map[string]any{"enabled": true, "slug": "-x", "port": 3000}, "Use de 1 a 32 letras minúsculas, números ou hífens, sem hífen no começo nem no fim."},
		{map[string]any{"enabled": true, "slug": "meu_bot", "port": 3000}, "Use de 1 a 32 letras minúsculas, números ou hífens, sem hífen no começo nem no fim."},
		{map[string]any{"enabled": true, "slug": strings.Repeat("a", 33), "port": 3000}, "Use de 1 a 32 letras minúsculas, números ou hífens, sem hífen no começo nem no fim."},
		{map[string]any{"enabled": true, "slug": "painel", "port": 3000}, "Esse endereço é reservado; escolha outro."},
		{map[string]any{"enabled": true, "slug": "www", "port": 3000}, "Esse endereço é reservado; escolha outro."},
		{map[string]any{"enabled": false, "slug": "api", "port": 3000}, "Esse endereço é reservado; escolha outro."},
		{map[string]any{"enabled": true, "slug": "ok", "port": 80}, "A porta deve ficar entre 1024 e 65535."},
		{map[string]any{"enabled": true, "slug": "ok", "port": 65536}, "A porta deve ficar entre 1024 e 65535."},
		{map[string]any{"enabled": true, "slug": "ok"}, "A porta deve ficar entre 1024 e 65535."},
	}
	for _, c := range bad {
		if r := put(c.body); r.code != http.StatusBadRequest || r.errMsg(t) != c.msg {
			t.Errorf("%v: %d %s", c.body, r.code, r.body)
		}
	}
	if got := rec.take(); len(got) != 0 {
		t.Fatalf("a refused save reached the agent: %+v", got)
	}
	// Spaces and capitals are forgiven.
	r := put(map[string]any{"enabled": true, "slug": "  Meu-Site ", "port": 3000})
	if r.code != http.StatusOK {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var out siteResp
	r.json(t, &out)
	if out.Site != (siteView{Enabled: true, Slug: "meu-site", Port: 3000, URL: "http://meu-site.litehost.example.test",
		Prefix: "http://", Suffix: ".litehost.example.test"}) {
		t.Fatalf("site %+v", out.Site)
	}
	// A disabled site may keep no slug at all.
	if r := put(map[string]any{"enabled": false, "slug": "", "port": 0}); r.code != http.StatusOK {
		t.Fatalf("disable without slug: %d %s", r.code, r.body)
	}
	var bot struct {
		Site siteView `json:"site"`
	}
	f.do("GET", "/api/bots/abcd1234", nil, nil).json(t, &bot)
	if bot.Site.Enabled || bot.Site.Slug != "" || bot.Site.URL != "" || bot.Site.Suffix != ".litehost.example.test" {
		t.Fatalf("bot view %+v", bot.Site)
	}
	if r := f.doJSON("PUT", "/api/bots/nonexist/site", map[string]any{}); r.code != http.StatusNotFound {
		t.Fatalf("unknown bot %d", r.code)
	}
}

func TestSitePortUniquePerNode(t *testing.T) {
	f := siteSetup(t)
	rec := &envRecorder{}
	f.agentWith(f.node.ID, f.token, protocol.Hello{TotalMB: 1004}, rec.handle)
	other, otok := f.extraNode("vps2", "")
	rec2 := &envRecorder{}
	f.agentWith(other.ID, otok, protocol.Hello{TotalMB: 1004}, rec2.handle)
	f.addBot("abcd1234", f.node.ID)
	f.addBot("efgh5678", f.node.ID)
	f.addBot("ijkl9012", other.ID)
	if err := f.st.SetEnv("abcd1234", map[string]string{"TOKEN": "x", "PORT": "80"}); err != nil {
		t.Fatal(err)
	}
	f.login()
	put := func(bot string, body any) resp { return f.doJSON("PUT", "/api/bots/"+bot+"/site", body) }

	r := put("abcd1234", map[string]any{"enabled": true, "slug": "primeiro", "port": 3000})
	if r.code != http.StatusOK {
		t.Fatalf("%d %s", r.code, r.body)
	}
	var out siteResp
	r.json(t, &out)
	if !out.RestartNeeded {
		t.Fatal("a running bot whose PORT changed needs a restart")
	}
	sets := rec.take()
	if len(sets) != 1 || sets[0].BotID != "abcd1234" || !sets[0].NoRestart || len(sets[0].Env) != 2 ||
		sets[0].Env["PORT"] != "3000" || sets[0].Env["TOKEN"] != "x" {
		t.Fatalf("set-env %+v", sets)
	}
	// The variables tab still shows the user's own values.
	var env map[string]string
	f.do("GET", "/api/bots/abcd1234/env", nil, nil).json(t, &env)
	if env["PORT"] != "80" {
		t.Fatalf("stored env %v", env)
	}

	if r := put("efgh5678", map[string]any{"enabled": true, "slug": "primeiro", "port": 3001}); r.code != http.StatusConflict ||
		r.errMsg(t) != "Esse endereço já é usado por outro bot." {
		t.Fatalf("slug taken: %d %s", r.code, r.body)
	}
	if r := put("efgh5678", map[string]any{"enabled": true, "slug": "segundo", "port": 3000}); r.code != http.StatusConflict ||
		r.errMsg(t) != "Outro bot desta máquina já usa a porta 3000." {
		t.Fatalf("port taken: %d %s", r.code, r.body)
	}
	if r := put("efgh5678", map[string]any{"enabled": false, "slug": "segundo", "port": 3000}); r.code != http.StatusOK {
		t.Fatalf("a disabled site may name a used port: %d %s", r.code, r.body)
	}
	r = put("ijkl9012", map[string]any{"enabled": true, "slug": "terceiro", "port": 3000})
	if r.code != http.StatusOK {
		t.Fatalf("another machine may use the port: %d %s", r.code, r.body)
	}
	if sets := rec2.take(); len(sets) != 1 || sets[0].Env["PORT"] != "3000" {
		t.Fatalf("set-env on the other machine %+v", sets)
	}

	// Renaming the slug of an enabled site doesn't touch the bot's variables.
	rec.take()
	r = put("abcd1234", map[string]any{"enabled": true, "slug": "renomeado", "port": 3000})
	r.json(t, &out)
	if r.code != http.StatusOK || out.RestartNeeded || len(rec.take()) != 0 || out.Site.URL != "http://renomeado.litehost.example.test" {
		t.Fatalf("rename: %d %s", r.code, r.body)
	}

	// Saving the variables keeps PORT on the site's port.
	if r := f.doJSON("PUT", "/api/bots/abcd1234/env", map[string]string{"PORT": "1", "B": "2"}); r.code != http.StatusOK {
		t.Fatalf("put env %d %s", r.code, r.body)
	}
	if sets := rec.take(); len(sets) != 1 || sets[0].Env["PORT"] != "3000" || sets[0].Env["B"] != "2" || sets[0].NoRestart {
		t.Fatalf("set-env from the variables tab %+v", sets)
	}
	if stored, _ := f.st.GetEnv("abcd1234"); stored["PORT"] != "1" {
		t.Fatalf("stored %v", stored)
	}

	// Turning the site off gives the bot its own PORT back.
	r = put("abcd1234", map[string]any{"enabled": false, "slug": "renomeado", "port": 3000})
	r.json(t, &out)
	if sets := rec.take(); r.code != http.StatusOK || !out.RestartNeeded || len(sets) != 1 || sets[0].Env["PORT"] != "1" {
		t.Fatalf("disable: %d %s %+v", r.code, r.body, sets)
	}
	// A stopped bot picks the change up when it starts: no restart to offer.
	if err := f.st.SetBotStatus("abcd1234", protocol.StatusStopped); err != nil {
		t.Fatal(err)
	}
	r = put("abcd1234", map[string]any{"enabled": true, "slug": "renomeado", "port": 3002})
	r.json(t, &out)
	if r.code != http.StatusOK || out.RestartNeeded || len(rec.take()) != 1 {
		t.Fatalf("stopped bot: %d %s", r.code, r.body)
	}

	// A machine that is offline can't get the new PORT: nothing is saved.
	f.addBot("mnop3456", f.node.ID)
	gone, _ := f.extraNode("vps3", "")
	if err := f.st.SetBotNode("mnop3456", gone.ID, protocol.StatusRunning); err != nil {
		t.Fatal(err)
	}
	if r := put("mnop3456", map[string]any{"enabled": true, "slug": "longe", "port": 3005}); r.code != http.StatusServiceUnavailable {
		t.Fatalf("offline: %d %s", r.code, r.body)
	}
	if b, _ := f.st.GetBot("mnop3456"); b.Site != (store.Site{}) {
		t.Fatalf("saved anyway: %+v", b.Site)
	}

	// While a move holds the bot, its site can't change.
	unlock, _ := f.jobs().TryLock("efgh5678", "move")
	if r := put("efgh5678", map[string]any{"enabled": true, "slug": "segundo", "port": 3009}); r.code != http.StatusConflict {
		t.Fatalf("during a move: %d %s", r.code, r.body)
	}
	unlock()
}

func TestMoveRefusesSitePortTakenOnTarget(t *testing.T) {
	f := siteSetup(t)
	f.setAccount(f.node, "c1")
	f.addBot("abcd1234", f.node.ID)
	holder, htok := f.extraNode("guarda", "c2")
	dest, dtok := f.extraNode("destino", "c3")
	f.addBot("efgh5678", dest.ID)
	if err := f.st.SetBotSite("efgh5678", store.Site{Enabled: true, Slug: "la", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetBotSite("abcd1234", store.Site{Enabled: true, Slug: "aqui", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	const bid = "00000000000000c1"
	f.okBackup(bid, "abcd1234", holder.ID, store.BackupAuto, 4, time.Now())
	sh := f.storeAgent(holder.ID, htok)
	sh.mu.Lock()
	sh.stored[bid] = []byte("zip!")
	sh.mu.Unlock()
	f.storeAgent(f.node.ID, f.token)
	sd := f.storeAgent(dest.ID, dtok)
	sd.archive = []byte("arquivos")
	f.login()
	const msg = "Outro bot da máquina de destino já usa a porta 3000."
	if r := f.doJSON("POST", "/api/bots/abcd1234/move", map[string]string{"nodeId": dest.ID}); r.code != http.StatusConflict || r.errMsg(t) != msg {
		t.Fatalf("move: %d %s", r.code, r.body)
	}
	if r := f.doJSON("POST", "/api/bots/abcd1234/restore", map[string]string{"backupId": bid, "nodeId": dest.ID}); r.code != http.StatusConflict || r.errMsg(t) != msg {
		t.Fatalf("restore elsewhere: %d %s", r.code, r.body)
	}
	if f.jobs().Busy("abcd1234") {
		t.Fatal("job lock kept after a refused plan")
	}
	if b, _ := f.st.GetBot("abcd1234"); b.NodeID != f.node.ID {
		t.Fatal("the bot moved")
	}
	// The other bot's site off: the move goes, and the site follows the bot.
	if err := f.st.SetBotSite("efgh5678", store.Site{Enabled: false, Slug: "la", Port: 3000}); err != nil {
		t.Fatal(err)
	}
	if r := f.doJSON("POST", "/api/bots/abcd1234/move", map[string]string{"nodeId": dest.ID}); r.code != http.StatusAccepted {
		t.Fatalf("move: %d %s", r.code, r.body)
	}
	waitFor(t, func() bool { b, _ := f.st.GetBot("abcd1234"); return b.NodeID == dest.ID && !f.jobs().Busy("abcd1234") })
	if b, _ := f.st.GetBot("abcd1234"); b.Site != (store.Site{Enabled: true, Slug: "aqui", Port: 3000}) {
		t.Fatalf("site after move %+v", b.Site)
	}
}
