//go:build companion_qualification

package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZabLaboratory/Orion/internal/bluehost"
)

// Exercise the installed Companion module's compiled HTTP client against the
// real preview operator and Blue runtime. Only the gateway identity is local.
func TestCompanionClientCallsPreview(t *testing.T) {
	module := os.Getenv("ORION_COMPANION_MODULE")
	if !filepath.IsAbs(module) {
		t.Fatal("ORION_COMPANION_MODULE must point at the extracted module's dist/api.js")
	}
	program := buildEngineBOperatorProgram(t, "call", "called", "", "", "")
	fixture := newEngineBOperatorFixtureOnSlot(t, bluehost.SlotPreview, program)
	defer fixture.host.Release(bluehost.SlotPreview, "test")
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	token := hex.EncodeToString(random[:])
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "test operator credential required", http.StatusUnauthorized)
			return
		}
		r.Header.Set("X-Authenticated-User", "companion-qualification")
		r.Header.Set("X-Authenticated-Role", "operator")
		http.StripPrefix("/orion", fixture.mux).ServeHTTP(w, r)
	}))
	defer gateway.Close()

	const probe = `
		const { OrionApi } = require(process.env.ORION_COMPANION_MODULE);
		const api = new OrionApi(process.env.COMPANION_TEST_URL, process.env.COMPANION_TEST_TOKEN);
		(async () => {
		    const called = await api.operatorCall("_", "call", "preview", "companion-preview");
		    if (!called.ok || called.data.status !== "fired") throw Error(JSON.stringify(called));
		    const unavailable = await api.operatorCall("_", "absent", "preview");
		    if (unavailable.ok || unavailable.status !== 409 || unavailable.code !== "ENTRYPOINT_UNKNOWN") {
		        throw Error(JSON.stringify(unavailable));
		    }
		})().catch(err => { console.error(err.message); process.exitCode = 1; });`
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "-e", probe)
	cmd.Env = append(os.Environ(), "COMPANION_TEST_URL="+gateway.URL, "COMPANION_TEST_TOKEN="+token)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("Companion client: %v: %s", err, output)
	}
	if got := fixture.peekVarSlot(t, bluehost.SlotPreview, "called"); got != "companion-preview" {
		t.Fatalf("preview runtime variable was %v", got)
	}
}
