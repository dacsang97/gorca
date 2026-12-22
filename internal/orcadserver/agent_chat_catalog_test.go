package orcadserver

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

func TestModelCatalogFailedRefreshKeepsListingAndHoldsAutomaticRetry(t *testing.T) {
	c := newModelCatalogs(t.TempDir())
	m := &agentSessionManager{}
	spec := &chatAgent{id: "missing-catalog-test-agent"}
	t.Setenv("GORCA_MISSING-CATALOG-TEST-AGENT_BIN", "")
	fetchedAt := time.Now().Add(-2 * modelCatalogTTL).UnixMilli()
	entry := &modelCatalogEntry{
		Catalog:   agentwire.Catalog{Models: []agentwire.Model{{ID: "saved-model", Default: true}}},
		Origin:    "probe",
		FetchedAt: fetchedAt,
	}
	c.entries[spec.id] = entry

	check := func(got catalogAnswer) {
		t.Helper()
		if got.origin != "probe" || got.fetchedAt != fetchedAt || got.unavailable != "cliMissing" ||
			len(got.catalog.Models) != 1 || got.catalog.Models[0].ID != "saved-model" || !got.catalog.Models[0].Default {
			t.Fatalf("lost last successful listing on failed refresh: %+v", got)
		}
	}
	check(c.read(m, spec, true, false))

	// Make movement of the retry deadline observable without sleeping.
	heldUntil := time.Now().Add(2 * modelCatalogFailureTTL)
	entry.retryAfter = heldUntil
	check(c.read(m, spec, true, false))
	if !entry.retryAfter.Equal(heldUntil) {
		t.Fatal("automatic read probed during the retry hold")
	}
	check(c.read(m, spec, true, true))
	if entry.retryAfter.Equal(heldUntil) {
		t.Fatal("explicit refresh did not bypass the retry hold")
	}

	expired := time.Now().Add(-time.Minute)
	entry.retryAfter = expired
	check(c.read(m, spec, true, false))
	if entry.retryAfter.Equal(expired) {
		t.Fatal("automatic refresh did not resume after the hold expired")
	}
}
