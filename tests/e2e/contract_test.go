package e2e

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	pinnedOrcadTag          = "orcad-v1.4.214-gorca.3"
	pinnedOrcadCommit       = "38cf724d32a0afb23815f3db9272dbcc42231d56"
	pinnedDaemonWireVersion = 68
)

type orcadReferenceCatalog struct {
	Reference struct {
		Tag                string `json:"tag"`
		Commit             string `json:"commit"`
		DaemonWireProtocol int    `json:"daemonWireProtocol"`
	} `json:"reference"`
	Scope        string              `json:"scope"`
	Sources      []string            `json:"sources"`
	RPC          []orcadRPCMethod    `json:"rpc"`
	TransportRPC []orcadTransportRPC `json:"transportRpc"`
	CLI          []string            `json:"cli"`
	CLISpecs     []orcadCLISpec      `json:"cliSpecs"`
	CLIPre       []orcadCLIPreRoute  `json:"cliPreDispatch"`
	OrcadFlags   []string            `json:"orcadFlags"`
}

type orcadRPCMethod struct {
	Name                   string   `json:"name"`
	Permission             string   `json:"permission"`
	Stream                 bool     `json:"stream"`
	HasParams              bool     `json:"hasParams"`
	RequiresStartupFeature bool     `json:"requiresStartupFeature"`
	StartupFeatures        []string `json:"startupFeatures"`
	DynamicStartupFeature  bool     `json:"dynamicStartupFeature"`
	MobileRoute            *string  `json:"mobileRoute"`
}

type orcadTransportRPC struct {
	Name       string `json:"name"`
	Transport  string `json:"transport"`
	Capability string `json:"capability"`
	HasParams  bool   `json:"hasParams"`
}

type orcadCLISpec struct {
	Command      string   `json:"command"`
	Aliases      []string `json:"aliases"`
	ArgumentMode string   `json:"argumentMode"`
	Destructive  bool     `json:"destructive"`
	AllowedFlags []string `json:"allowedFlags"`
}

type orcadCLIPreRoute struct {
	Form                        string `json:"form"`
	RegisteredInCLICommandNames *bool  `json:"registeredInCliCommandNames,omitempty"`
	Behavior                    string `json:"behavior"`
}

type installedDesktopObservation struct {
	AppID                 string `json:"appId"`
	Version               string `json:"version"`
	Commit                string `json:"commit"`
	ExeSha256             string `json:"exeSha256"`
	OrcadServerSha256     string `json:"orcadServerSha256"`
	StateSchemaVersion    int    `json:"stateSchemaVersion"`
	DaemonProtocolVersion int    `json:"daemonProtocolVersion"`
}

type migrationManifestContract struct {
	ContractVersion        int    `json:"contractVersion"`
	ReferenceCatalogSha256 string `json:"referenceCatalogSha256"`
	DaemonBaseline         struct {
		Tag                  string `json:"tag"`
		Commit               string `json:"commit"`
		DaemonWireProtocol   int    `json:"daemonWireProtocol"`
		SQLiteSchemaVersion  int    `json:"sqliteSchemaVersion"`
		ProfileIndexSchema   int    `json:"profileIndexSchemaVersion"`
		PinnedNodeVersion    string `json:"pinnedNodeVersion"`
		WindowsArchiveSha256 string `json:"windowsArchiveSha256"`
	} `json:"daemonBaseline"`
	ObservedInstalledDesktop map[string]installedDesktopObservation `json:"observedInstalledDesktop"`
	Clusters                 []struct {
		ID              string   `json:"id"`
		RootScope       string   `json:"rootScope"`
		Classification  string   `json:"classification"`
		Paths           []string `json:"paths"`
		Authority       string   `json:"authority"`
		SchemaVersion   int      `json:"schemaVersion"`
		ContainsSecrets bool     `json:"containsSecrets"`
		StableIDs       []string `json:"stableIds"`
		AbortConditions []string `json:"abortConditions"`
	} `json:"clusters"`
	Normalization struct {
		EphemeralFieldsAllowedToStrip []string `json:"ephemeralFieldsAllowedToStrip"`
		SignPreservingTimestampFields []string `json:"signPreservingTimestampFields"`
		PreservedSemanticFields       []string `json:"preservedSemanticFields"`
	} `json:"normalization"`
	TargetGates map[string]targetGateState `json:"targetGates"`
}

type targetGateState struct {
	Status                                 string   `json:"status"`
	RealInstallOracle                      string   `json:"realInstallOracle"`
	BidirectionalRemoteAndMobileTranscript string   `json:"bidirectionalRemoteAndMobileTranscript"`
	CredentialTransferVerified             string   `json:"credentialTransferVerified"`
	DurableSourceHandoffFence              string   `json:"durableSourceHandoffFence"`
	OracleArtifactPath                     string   `json:"oracleArtifactPath"`
	OracleArtifactSha256                   string   `json:"oracleArtifactSha256"`
	TranscriptArtifactPath                 string   `json:"transcriptArtifactPath"`
	TranscriptArtifactSha256               string   `json:"transcriptArtifactSha256"`
	FenceProofArtifactPath                 string   `json:"fenceProofArtifactPath"`
	FenceProofArtifactSha256               string   `json:"fenceProofArtifactSha256"`
	Blockers                               []string `json:"blockers"`
}

type syntheticFixtureSuite struct {
	FixtureSuiteVersion int                    `json:"fixtureSuiteVersion"`
	Provenance          string                 `json:"provenance"`
	Cases               []syntheticFixtureCase `json:"cases"`
}

type syntheticFixtureCase struct {
	ID                    string `json:"id"`
	StorageClassification string `json:"storageClassification"`
	HasAuthorityMarker    bool   `json:"hasAuthorityMarker"`
	HasDatabaseBackup     bool   `json:"hasDatabaseBackup"`
	HasJSONExport         bool   `json:"hasJsonExport"`
	ExpectedDecision      string `json:"expectedDecision"`
	ExpectedErrorCode     string `json:"expectedErrorCode"`
	ProfileIndex          *struct {
		SchemaVersion   int    `json:"schemaVersion"`
		ActiveProfileID string `json:"activeProfileId"`
		Profiles        []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Kind string `json:"kind"`
		} `json:"profiles"`
	} `json:"profileIndex"`
	MoveIntent *struct {
		ID               string `json:"id"`
		Version          int    `json:"version"`
		SourceProfileID  string `json:"sourceProfileId"`
		TargetProfileID  string `json:"targetProfileId"`
		ParticipantState string `json:"participantState"`
	} `json:"moveIntent"`
	OutgoingEnvironments *struct {
		Version      int               `json:"version"`
		Environments []json.RawMessage `json:"environments"`
		Sidecar      struct {
			Version int                        `json:"version"`
			Entries map[string]json.RawMessage `json:"entries"`
		} `json:"sidecar"`
	} `json:"outgoingEnvironments"`
	IncomingPairing *struct {
		InstallationID string            `json:"installationId"`
		FallbackPort   int               `json:"fallbackPort"`
		Devices        []json.RawMessage `json:"devices"`
	} `json:"incomingPairing"`
}

func sha256LFNormalized(raw []byte) string {
	normalized := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	sum := sha256.Sum256(normalized)
	return hex.EncodeToString(sum[:])
}

func TestContractOrcadReferenceCatalogInvariants(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "orcad-reference.json"))
	if err != nil {
		t.Fatalf("read orcad-reference.json: %v", err)
	}
	contractRaw, err := os.ReadFile(filepath.Join("testdata", "migration-manifest-contract.json"))
	if err != nil {
		t.Fatalf("read migration-manifest-contract.json: %v", err)
	}
	var contract migrationManifestContract
	if err := json.Unmarshal(contractRaw, &contract); err != nil {
		t.Fatalf("parse migration-manifest-contract.json: %v", err)
	}
	gotCatalogSha := sha256LFNormalized(raw)
	if gotCatalogSha != contract.ReferenceCatalogSha256 {
		t.Fatalf("orcad-reference.json sha256 = %s, want %s (unverified edit or stale digest)",
			gotCatalogSha, contract.ReferenceCatalogSha256)
	}

	var catalog orcadReferenceCatalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		t.Fatalf("parse orcad-reference.json: %v", err)
	}
	if catalog.Reference.Tag != pinnedOrcadTag {
		t.Fatalf("reference tag = %q, want %q", catalog.Reference.Tag, pinnedOrcadTag)
	}
	if catalog.Reference.Commit != pinnedOrcadCommit {
		t.Fatalf("reference commit = %q, want %q", catalog.Reference.Commit, pinnedOrcadCommit)
	}
	if catalog.Reference.DaemonWireProtocol != pinnedDaemonWireVersion {
		t.Fatalf("daemonWireProtocol = %d, want %d", catalog.Reference.DaemonWireProtocol, pinnedDaemonWireVersion)
	}
	if len(catalog.RPC) != 1245 {
		t.Fatalf("shipped RPC count = %d, want 1245 (dark-build switches excluded)", len(catalog.RPC))
	}
	if len(catalog.TransportRPC) != 1 || catalog.TransportRPC[0].Name != "rpc.readStagedReply" {
		t.Fatalf("transportRpc mismatch: %+v", catalog.TransportRPC)
	}
	if len(catalog.CLI) != 455 {
		t.Fatalf("CLI route count = %d, want 455", len(catalog.CLI))
	}
	if len(catalog.CLISpecs) != 454 {
		t.Fatalf("CLI spec count = %d, want 454", len(catalog.CLISpecs))
	}
	if len(catalog.CLIPre) < 4 {
		t.Fatalf("cliPreDispatch missing shims: %+v", catalog.CLIPre)
	}
	sawTmuxShim := false
	for _, pre := range catalog.CLIPre {
		if strings.HasPrefix(pre.Form, "agent-teams-tmux") && pre.RegisteredInCLICommandNames != nil && *pre.RegisteredInCLICommandNames {
			sawTmuxShim = true
		}
	}
	if !sawTmuxShim {
		t.Fatalf("cliPreDispatch missing verified agent-teams-tmux shim: %+v", catalog.CLIPre)
	}
	for _, requiredFlag := range []string{"--port", "--bind", "--version", "--reclaim-stale-lock", "--orcad-native-preflight", "--windows-breakaway-launch"} {
		if !slices.Contains(catalog.OrcadFlags, requiredFlag) {
			t.Fatalf("orcadFlags missing %q", requiredFlag)
		}
	}

	validPerms := map[string]bool{
		"accounts-admin":  true,
		"desktop-control": true,
		"device-self":     true,
		"host-admin":      true,
		"pairing-admin":   true,
		"settings-write":  true,
		"skills-admin":    true,
		"workspace":       true,
	}
	validRoutes := map[string]bool{
		"execution-host":     true,
		"paired-desktop":     true,
		"default-scope-host": true,
	}
	darkBuildForbidden := map[string]bool{
		"layout.apply":           true,
		"layout.reopenHeldPanes": true,
		"sidebarInputs.read":     true,
		"sidebarSession.begin":   true,
		"ui.setCollapsed":        true,
	}

	streamCount := 0
	prevRPC := ""
	for _, m := range catalog.RPC {
		if m.Name == "" {
			t.Fatal("empty RPC method name")
		}
		if prevRPC != "" && m.Name <= prevRPC {
			t.Fatalf("RPC catalog not strictly sorted or contains duplicate: %q after %q", m.Name, prevRPC)
		}
		prevRPC = m.Name
		if darkBuildForbidden[m.Name] {
			t.Fatalf("non-shipped dark-build RPC method %q leaked into reference catalog", m.Name)
		}
		if !validPerms[m.Permission] {
			t.Fatalf("RPC %q has unknown permission %q", m.Name, m.Permission)
		}
		if m.MobileRoute != nil && !validRoutes[*m.MobileRoute] {
			t.Fatalf("RPC %q has unknown mobileRoute %q", m.Name, *m.MobileRoute)
		}
		if m.Stream {
			streamCount++
		}
	}
	if streamCount != 33 {
		t.Fatalf("streaming RPC count = %d, want 33", streamCount)
	}

	prevCLI := ""
	for _, route := range catalog.CLI {
		if strings.TrimSpace(route) == "" {
			t.Fatal("empty CLI route")
		}
		if prevCLI != "" && route <= prevCLI {
			t.Fatalf("CLI catalog not strictly sorted or contains duplicate: %q after %q", route, prevCLI)
		}
		prevCLI = route
	}
}

func evaluateFixtureDecision(tc syntheticFixtureCase) (string, string) {
	hasRetainedSQLiteAuthority := tc.HasAuthorityMarker || tc.HasDatabaseBackup || tc.HasJSONExport
	if tc.StorageClassification == "json-only" && hasRetainedSQLiteAuthority {
		return "abort-missing-sqlite-authority", "sqlite_authority_missing_database"
	}
	if tc.MoveIntent != nil {
		switch tc.MoveIntent.ParticipantState {
		case "source_before_target_after":
			return "replay-move-intent-on-staging", ""
		case "source_conflict_target_after":
			return "abort-move-intent-conflict", "profile_move_source_conflict"
		default:
			return "abort-move-intent-unrecognized", "profile_move_unrecognized_state"
		}
	}
	if tc.OutgoingEnvironments != nil || tc.IncomingPairing != nil {
		return "stage-remotes-require-handoff-fence", ""
	}
	switch tc.StorageClassification {
	case "both", "sqlite-only":
		return "import-sqlite-only", ""
	case "json-only":
		return "import-legacy-json", ""
	default:
		return "abort-unknown-storage", "unknown_storage_classification"
	}
}

func TestContractMigrationManifestAndFixtureCorpus(t *testing.T) {
	contractRaw, err := os.ReadFile(filepath.Join("testdata", "migration-manifest-contract.json"))
	if err != nil {
		t.Fatalf("read migration-manifest-contract.json: %v", err)
	}
	var contract migrationManifestContract
	if err := json.Unmarshal(contractRaw, &contract); err != nil {
		t.Fatalf("parse migration-manifest-contract.json: %v", err)
	}
	if contract.ContractVersion != 1 {
		t.Fatalf("contractVersion = %d, want 1", contract.ContractVersion)
	}
	if contract.DaemonBaseline.Commit != pinnedOrcadCommit || contract.DaemonBaseline.DaemonWireProtocol != pinnedDaemonWireVersion {
		t.Fatalf("manifest baseline mismatch: %+v", contract.DaemonBaseline)
	}

	requiredClusters := []string{
		"profile-index",
		"profile-state-sqlite",
		"profile-state-legacy-json",
		"profile-move-intents",
		"browser-session-meta",
		"outgoing-remote-environments",
		"incoming-host-identity-and-pairing",
		"userdata-sealed-cloud-and-plugin-secrets",
		"shared-home-orca-credentials",
		"volatile-excluded",
	}
	seenClusters := make(map[string]string, len(contract.Clusters))
	var volatilePaths []string
	var homeOrcaScope string
	for _, c := range contract.Clusters {
		if len(c.Paths) == 0 || len(c.AbortConditions) == 0 || c.Authority == "" || c.RootScope == "" {
			t.Fatalf("cluster %q is incomplete: %+v", c.ID, c)
		}
		seenClusters[c.ID] = c.Classification
		if c.ID == "volatile-excluded" {
			volatilePaths = c.Paths
		}
		if c.ID == "shared-home-orca-credentials" {
			homeOrcaScope = c.RootScope
		}
	}
	for _, id := range requiredClusters {
		if _, ok := seenClusters[id]; !ok {
			t.Fatalf("missing required manifest cluster %q", id)
		}
	}
	if homeOrcaScope != "home-dot-orca" {
		t.Fatalf("shared-home-orca-credentials rootScope = %q, want home-dot-orca", homeOrcaScope)
	}
	for _, mustExclude := range []string{"daemon", "logs", "orcad.lock", ".profile-state-access", "orca-runtime.json", "orca-runtime-restarting.json"} {
		if !slices.Contains(volatilePaths, mustExclude) {
			t.Fatalf("volatile-excluded cluster must reject %q", mustExclude)
		}
	}

	fixturesRaw, err := os.ReadFile(filepath.Join("testdata", "fixtures", "v1", "fixtures.json"))
	if err != nil {
		t.Fatalf("read fixtures.json: %v", err)
	}
	var suite syntheticFixtureSuite
	if err := json.Unmarshal(fixturesRaw, &suite); err != nil {
		t.Fatalf("parse fixtures.json: %v", err)
	}
	if suite.FixtureSuiteVersion != 1 || len(suite.Cases) < 6 {
		t.Fatalf("unexpected fixture suite metadata: version=%d cases=%d", suite.FixtureSuiteVersion, len(suite.Cases))
	}

	profileIDPattern := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	for _, tc := range suite.Cases {
		gotDecision, gotErrCode := evaluateFixtureDecision(tc)
		if gotDecision != tc.ExpectedDecision || gotErrCode != tc.ExpectedErrorCode {
			t.Fatalf("fixture %q decision = (%q, %q), want (%q, %q)",
				tc.ID, gotDecision, gotErrCode, tc.ExpectedDecision, tc.ExpectedErrorCode)
		}
		if tc.ProfileIndex != nil {
			for _, p := range tc.ProfileIndex.Profiles {
				if !profileIDPattern.MatchString(p.ID) {
					t.Fatalf("fixture %q has invalid profile ID %q", tc.ID, p.ID)
				}
			}
		}
		if tc.OutgoingEnvironments != nil {
			if _, ok := tc.OutgoingEnvironments.Sidecar.Entries["env-future-kind"]; !ok {
				t.Fatalf("fixture %q must preserve unreadable future sidecar entry", tc.ID)
			}
		}
	}
}

func normalizeOracleValue(v any, stripKeys, signTimestampKeys map[string]bool) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, val := range typed {
			if stripKeys[k] {
				out[k] = "<ephemeral>"
				continue
			}
			if signTimestampKeys[k] {
				if num, ok := val.(json.Number); ok {
					if i, err := num.Int64(); err == nil {
						if i == 0 {
							out[k] = json.Number("0")
						} else if i > 0 {
							out[k] = "<positive-ts>"
						} else {
							out[k] = num
						}
						continue
					}
				}
			}
			out[k] = normalizeOracleValue(val, stripKeys, signTimestampKeys)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, elem := range typed {
			out[i] = normalizeOracleValue(elem, stripKeys, signTimestampKeys)
		}
		return out
	default:
		return typed
	}
}

// normalizeOracleStream decodes every JSON/NDJSON frame in raw until io.EOF so
// trailing frames in streaming RPC transcripts are never silently ignored.
func normalizeOracleStream(raw []byte, ephemeral, signTimestamps []string) ([]byte, error) {
	strip := make(map[string]bool, len(ephemeral))
	for _, k := range ephemeral {
		strip[k] = true
	}
	signTS := make(map[string]bool, len(signTimestamps))
	for _, k := range signTimestamps {
		signTS[k] = true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var frames []any
	for {
		var parsed any
		err := dec.Decode(&parsed)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		frames = append(frames, normalizeOracleValue(parsed, strip, signTS))
	}
	if len(frames) == 0 {
		return nil, errors.New("empty oracle stream")
	}
	return json.Marshal(frames)
}

func TestContractOracleNormalizerPreservesSemanticIdentity(t *testing.T) {
	contractRaw, err := os.ReadFile(filepath.Join("testdata", "migration-manifest-contract.json"))
	if err != nil {
		t.Fatal(err)
	}
	var contract migrationManifestContract
	if err := json.Unmarshal(contractRaw, &contract); err != nil {
		t.Fatal(err)
	}
	ephemeral := contract.Normalization.EphemeralFieldsAllowedToStrip
	signTS := contract.Normalization.SignPreservingTimestampFields

	runA := []byte("{\"runtimeId\":\"rt_aaa\",\"startedAtMs\":100,\"updatedAt\":1730000100000,\"lastSeenAt\":1730000200000,\"worktreeId\":\"wt_1\",\"permission\":\"workspace\",\"code\":\"unauthorized\",\"events\":[{\"id\":\"ev_1\"},{\"id\":\"ev_2\"}]}\n{\"seq\":2,\"status\":\"done\"}\n")
	runB := []byte("{\"runtimeId\":\"rt_bbb\",\"startedAtMs\":999,\"updatedAt\":1730000100000,\"lastSeenAt\":1730009999999,\"worktreeId\":\"wt_1\",\"permission\":\"workspace\",\"code\":\"unauthorized\",\"events\":[{\"id\":\"ev_1\"},{\"id\":\"ev_2\"}]}\n{\"seq\":2,\"status\":\"done\"}\n")
	normA, err := normalizeOracleStream(runA, ephemeral, signTS)
	if err != nil {
		t.Fatal(err)
	}
	normB, err := normalizeOracleStream(runB, ephemeral, signTS)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(normA, normB) {
		t.Fatalf("ephemeral runtimeId/startedAtMs/positive-lastSeenAt difference was not normalized:\nA=%s\nB=%s", normA, normB)
	}

	mutatedCases := map[string][]byte{
		"stable-id-changed":         []byte("{\"runtimeId\":\"rt_bbb\",\"startedAtMs\":999,\"updatedAt\":1730000100000,\"lastSeenAt\":1730009999999,\"worktreeId\":\"wt_2\",\"permission\":\"workspace\",\"code\":\"unauthorized\",\"events\":[{\"id\":\"ev_1\"},{\"id\":\"ev_2\"}]}\n{\"seq\":2,\"status\":\"done\"}\n"),
		"permission-changed":        []byte("{\"runtimeId\":\"rt_bbb\",\"startedAtMs\":999,\"updatedAt\":1730000100000,\"lastSeenAt\":1730009999999,\"worktreeId\":\"wt_1\",\"permission\":\"host-admin\",\"code\":\"unauthorized\",\"events\":[{\"id\":\"ev_1\"},{\"id\":\"ev_2\"}]}\n{\"seq\":2,\"status\":\"done\"}\n"),
		"error-code-changed":        []byte("{\"runtimeId\":\"rt_bbb\",\"startedAtMs\":999,\"updatedAt\":1730000100000,\"lastSeenAt\":1730009999999,\"worktreeId\":\"wt_1\",\"permission\":\"workspace\",\"code\":\"ok\",\"events\":[{\"id\":\"ev_1\"},{\"id\":\"ev_2\"}]}\n{\"seq\":2,\"status\":\"done\"}\n"),
		"event-order-reversed":      []byte("{\"runtimeId\":\"rt_bbb\",\"startedAtMs\":999,\"updatedAt\":1730000100000,\"lastSeenAt\":1730009999999,\"worktreeId\":\"wt_1\",\"permission\":\"workspace\",\"code\":\"unauthorized\",\"events\":[{\"id\":\"ev_2\"},{\"id\":\"ev_1\"}]}\n{\"seq\":2,\"status\":\"done\"}\n"),
		"unscanned-offer-vs-paired": []byte("{\"runtimeId\":\"rt_bbb\",\"startedAtMs\":999,\"updatedAt\":1730000100000,\"lastSeenAt\":0,\"worktreeId\":\"wt_1\",\"permission\":\"workspace\",\"code\":\"unauthorized\",\"events\":[{\"id\":\"ev_1\"},{\"id\":\"ev_2\"}]}\n{\"seq\":2,\"status\":\"done\"}\n"),
		"durable-updatedAt-changed": []byte("{\"runtimeId\":\"rt_bbb\",\"startedAtMs\":999,\"updatedAt\":1730000999999,\"lastSeenAt\":1730009999999,\"worktreeId\":\"wt_1\",\"permission\":\"workspace\",\"code\":\"unauthorized\",\"events\":[{\"id\":\"ev_1\"},{\"id\":\"ev_2\"}]}\n{\"seq\":2,\"status\":\"done\"}\n"),
		"second-ndjson-frame-diff":  []byte("{\"runtimeId\":\"rt_bbb\",\"startedAtMs\":999,\"updatedAt\":1730000100000,\"lastSeenAt\":1730009999999,\"worktreeId\":\"wt_1\",\"permission\":\"workspace\",\"code\":\"unauthorized\",\"events\":[{\"id\":\"ev_1\"},{\"id\":\"ev_2\"}]}\n{\"seq\":2,\"status\":\"error\"}\n"),
	}
	for name, candidate := range mutatedCases {
		normCandidate, err := normalizeOracleStream(candidate, ephemeral, signTS)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if bytes.Equal(normA, normCandidate) {
			t.Fatalf("normalizer masked semantic difference in %s", name)
		}
	}
}

var (
	hex40Pattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hex64Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func verifyRealEvidenceArtifact(baseDir, relPath, expectedSha256, label string) error {
	if relPath == "" || !hex64Pattern.MatchString(expectedSha256) {
		return fmt.Errorf("%s artifact path/sha256 missing", label)
	}
	cleaned := filepath.Clean(relPath)
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return fmt.Errorf("%s artifact path %q must be relative to testdata", label, relPath)
	}
	raw, err := os.ReadFile(filepath.Join(baseDir, cleaned))
	if err != nil {
		return fmt.Errorf("%s artifact unreadable: %w", label, err)
	}
	if sha256LFNormalized(raw) != expectedSha256 {
		return fmt.Errorf("%s artifact sha256 mismatch", label)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	frameCount := 0
	for {
		var frame map[string]any
		err := dec.Decode(&frame)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%s artifact invalid JSON at frame %d: %w", label, frameCount, err)
		}
		frameCount++
		if frame["provenance"] != "real-installed-orca" {
			return fmt.Errorf("%s artifact frame %d provenance = %v, want real-installed-orca (synthetic fixtures rejected)", label, frameCount, frame["provenance"])
		}
	}
	if frameCount == 0 {
		return fmt.Errorf("%s artifact contains zero JSON frames", label)
	}
	return nil
}

func checkTargetGateReadiness(contract migrationManifestContract, target, testdataDir string) error {
	gate, ok := contract.TargetGates[target]
	if !ok {
		return fmt.Errorf("target %q missing from migration-manifest-contract.json", target)
	}
	var reasons []string
	obs, hasObs := contract.ObservedInstalledDesktop[target]
	hasBinaryProvenance := hex40Pattern.MatchString(obs.Commit) || hex64Pattern.MatchString(obs.ExeSha256)
	if !hasObs || obs.Version == "" || !hasBinaryProvenance || obs.StateSchemaVersion <= 0 || obs.DaemonProtocolVersion <= 0 {
		reasons = append(reasons, fmt.Sprintf("observedInstalledDesktop[%s] incomplete", target))
	}
	if gate.Status != "ready" {
		reasons = append(reasons, fmt.Sprintf("status=%s", gate.Status))
	}
	if gate.RealInstallOracle != "verified" {
		reasons = append(reasons, fmt.Sprintf("realInstallOracle=%s", gate.RealInstallOracle))
	}
	if gate.BidirectionalRemoteAndMobileTranscript != "verified" {
		reasons = append(reasons, fmt.Sprintf("bidirectionalRemoteAndMobileTranscript=%s", gate.BidirectionalRemoteAndMobileTranscript))
	}
	if gate.CredentialTransferVerified != "verified" {
		reasons = append(reasons, fmt.Sprintf("credentialTransferVerified=%s", gate.CredentialTransferVerified))
	}
	if gate.DurableSourceHandoffFence != "verified" {
		reasons = append(reasons, fmt.Sprintf("durableSourceHandoffFence=%s", gate.DurableSourceHandoffFence))
	}
	if err := verifyRealEvidenceArtifact(testdataDir, gate.OracleArtifactPath, gate.OracleArtifactSha256, "oracle"); err != nil {
		reasons = append(reasons, err.Error())
	}
	if err := verifyRealEvidenceArtifact(testdataDir, gate.TranscriptArtifactPath, gate.TranscriptArtifactSha256, "transcript"); err != nil {
		reasons = append(reasons, err.Error())
	}
	if err := verifyRealEvidenceArtifact(testdataDir, gate.FenceProofArtifactPath, gate.FenceProofArtifactSha256, "fenceProof"); err != nil {
		reasons = append(reasons, err.Error())
	}
	for _, b := range gate.Blockers {
		reasons = append(reasons, "blocker: "+b)
	}
	if len(reasons) > 0 {
		return errors.New(strings.Join(reasons, "; "))
	}
	return nil
}

func TestContractTargetGateFailsClosedWhenBlocked(t *testing.T) {
	contractRaw, err := os.ReadFile(filepath.Join("testdata", "migration-manifest-contract.json"))
	if err != nil {
		t.Fatal(err)
	}
	var contract migrationManifestContract
	if err := json.Unmarshal(contractRaw, &contract); err != nil {
		t.Fatal(err)
	}
	if err := checkTargetGateReadiness(contract, "windows-amd64", "testdata"); err != nil {
		t.Fatalf("expected windows-amd64 gate to be ready with live verified artifacts, got: %v", err)
	}
	if err := checkTargetGateReadiness(contract, "darwin-arm64", "testdata"); err == nil {
		t.Fatal("expected darwin-arm64 gate to fail closed while blockers remain, but got nil")
	}

	tmp := t.TempDir()
	writeEvidence := func(name, provenance string) (string, string) {
		body := []byte(fmt.Sprintf("{\"provenance\":%q,\"verified\":true}\n", provenance))
		if err := os.WriteFile(filepath.Join(tmp, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
		return name, sha256LFNormalized(body)
	}
	oraclePath, oracleSha := writeEvidence("oracle.json", "real-installed-orca")
	txPath, txSha := writeEvidence("transcript.ndjson", "real-installed-orca")
	fencePath, fenceSha := writeEvidence("fence.json", "real-installed-orca")

	readyContract := migrationManifestContract{
		ObservedInstalledDesktop: map[string]installedDesktopObservation{
			"windows-amd64": {
				AppID:                 "com.stablyai.orca",
				Version:               "1.4.290",
				Commit:                "0123456789abcdef0123456789abcdef01234567",
				StateSchemaVersion:    1,
				DaemonProtocolVersion: 67,
			},
		},
		TargetGates: map[string]targetGateState{
			"windows-amd64": {
				Status:                                 "ready",
				RealInstallOracle:                      "verified",
				BidirectionalRemoteAndMobileTranscript: "verified",
				CredentialTransferVerified:             "verified",
				DurableSourceHandoffFence:              "verified",
				OracleArtifactPath:                     oraclePath,
				OracleArtifactSha256:                   oracleSha,
				TranscriptArtifactPath:                 txPath,
				TranscriptArtifactSha256:               txSha,
				FenceProofArtifactPath:                 fencePath,
				FenceProofArtifactSha256:               fenceSha,
			},
		},
	}
	if err := checkTargetGateReadiness(readyContract, "windows-amd64", tmp); err != nil {
		t.Fatalf("expected fully verified gate with real artifacts to pass, got: %v", err)
	}

	// Synthetic provenance must still be rejected even if every string flag says "ready"/"verified".
	synthPath, synthSha := writeEvidence("synth.json", "synthetic-contract-fixtures")
	synthGate := readyContract.TargetGates["windows-amd64"]
	synthGate.OracleArtifactPath = synthPath
	synthGate.OracleArtifactSha256 = synthSha
	readyContract.TargetGates["windows-amd64"] = synthGate
	if err := checkTargetGateReadiness(readyContract, "windows-amd64", tmp); err == nil {
		t.Fatal("expected synthetic provenance to be rejected by target gate")
	}
}

func TestContractTargetReleaseReadinessGate(t *testing.T) {
	if os.Getenv("GORCA_REQUIRE_TARGET_GATE") != "1" {
		t.Skip("set GORCA_REQUIRE_TARGET_GATE=1 to enforce live target oracle & fence gate")
	}
	target := os.Getenv("GORCA_TARGET_PLATFORM")
	if target == "" {
		target = "windows-amd64"
	}
	contractRaw, err := os.ReadFile(filepath.Join("testdata", "migration-manifest-contract.json"))
	if err != nil {
		t.Fatal(err)
	}
	var contract migrationManifestContract
	if err := json.Unmarshal(contractRaw, &contract); err != nil {
		t.Fatal(err)
	}
	if err := checkTargetGateReadiness(contract, target, "testdata"); err != nil {
		t.Fatalf("target readiness gate FAILED for %s: %v", target, err)
	}
}
