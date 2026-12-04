package catalog_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/hoangnecon/deepseek-agy/internal/catalog"
)

func decodeJSONMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal json: %v\nbody: %s", err, data)
	}
	return m
}

func TestInjectAvailableModelsSlotsGroupingSortsAndContextMath(t *testing.T) {
	input := []byte(`{
		"models": {
			"gemini-4-neon-high": {"model": "MODEL_PLACEHOLDER_M1", "displayName": "Gemini 4 Neon (High)"},
			"native-occupied": {"model": "MODEL_PLACEHOLDER_M334", "displayName": "Native Slot 334"}
		},
		"groupedModels": {
			"gemini-4-neon": {
				"displayName": "Gemini 4 Neon",
				"defaultThinkingSuffix": "high",
				"supportedThinkingLevels": [{"thinkingSuffix": "high", "thinkingDisplayName": "High"}]
			}
		},
		"agentModelSorts": [
			{"displayName": "Other", "groups": [{"displayName": "Models", "modelIds": ["native-occupied"]}]},
			{"displayName": "Recommended", "groups": [{"displayName": "Models", "modelIds": ["gemini-4-neon-high"]}]}
		]
	}`)

	out, mutated, err := catalog.InjectAvailableModels(input, catalog.Options{})
	if err != nil {
		t.Fatalf("InjectAvailableModels: %v", err)
	}
	if !mutated {
		t.Fatalf("expected mutated=true")
	}

	doc := decodeJSONMap(t, out)
	models := doc["models"].(map[string]any)

	// Native models untouched and no orchestrator bypass injected.
	if _, ok := models["gemini-4-neon-high"]; !ok {
		t.Fatalf("native model gemini-4-neon-high missing")
	}
	if _, ok := models["gemini-pro-orchestrator"]; ok {
		t.Fatalf("must NEVER inject gemini-pro-orchestrator")
	}
	if _, ok := models["byom/deepseek-v4-pro-high"]; ok {
		t.Fatalf("deepseek-v4-pro must be disabled by default")
	}

	// Verify occupied M334 was skipped and slots are in M335..M365 and distinct.
	seenSlots := map[string]bool{"MODEL_PLACEHOLDER_M334": true}
	expectedKeys := []string{
		"byom/deepseek-flash-low",
		"byom/deepseek-flash-high",
		"byom/deepseek-flash-xhigh",
		"byom/deepseek-flash-fast",
	}
	for _, k := range expectedKeys {
		entry, ok := models[k].(map[string]any)
		if !ok {
			t.Fatalf("missing injected model %s", k)
		}
		slot, _ := entry["model"].(string)
		if slot == "" || slot == "MODEL_PLACEHOLDER_M334" || seenSlots[slot] {
			t.Fatalf("model %s got invalid/colliding slot %q", k, slot)
		}
		seenSlots[slot] = true
		if entry["apiProvider"] != "API_PROVIDER_GOOGLE_GEMINI" {
			t.Fatalf("%s apiProvider = %v", k, entry["apiProvider"])
		}
		if entry["modelProvider"] != "MODEL_PROVIDER_GOOGLE" {
			t.Fatalf("%s modelProvider = %v", k, entry["modelProvider"])
		}
		if entry["toolFormatterType"] != "TOOL_FORMATTER_TYPE_NONE" {
			t.Fatalf("%s toolFormatterType = %v", k, entry["toolFormatterType"])
		}
		if entry["supportsVideo"] != false || entry["supportsPdf"] != false {
			t.Fatalf("%s unexpected video/pdf support: %+v", k, entry)
		}
		if entry["supportsImages"] != true {
			t.Fatalf("%s expected supportsImages=true, got %v", k, entry["supportsImages"])
		}
		mimes := entry["supportedMimeTypes"].(map[string]any)
		for _, mime := range []string{"text/plain", "image/png", "image/jpeg", "image/webp", "image/gif"} {
			if mimes[mime] != true {
				t.Fatalf("%s missing supportedMimeType %s", k, mime)
			}
		}
		quota := entry["quotaInfo"].(map[string]any)
		if quota["remainingFraction"] != 1.0 {
			t.Fatalf("%s remainingFraction = %v", k, quota["remainingFraction"])
		}
		assertValidDeepSeekIconDetails(t, k, entry)
	}

	// Verify shared 1,048,576 context math and thinking fields per variant.
	low := models["byom/deepseek-flash-low"].(map[string]any)
	if low["modelUrl"] != "gemini-api://deepseek-flash@low" || low["thinkingLevel"] != float64(1) || low["maxOutputTokens"] != float64(65536) || low["maxTokens"] != float64(1032192) || low["supportsThinking"] != true || low["supportsThoughtCirculation"] != true {
		t.Fatalf("unexpected low entry: %+v", low)
	}

	high := models["byom/deepseek-flash-high"].(map[string]any)
	if high["modelUrl"] != "gemini-api://deepseek-flash@high" || high["thinkingLevel"] != float64(3) || high["maxOutputTokens"] != float64(65536) || high["maxTokens"] != float64(1032192) || high["recommended"] != true {
		t.Fatalf("unexpected high entry: %+v", high)
	}

	xhigh := models["byom/deepseek-flash-xhigh"].(map[string]any)
	if xhigh["modelUrl"] != "gemini-api://deepseek-flash@xhigh" || xhigh["thinkingLevel"] != float64(4) || xhigh["maxOutputTokens"] != float64(131072) || xhigh["maxTokens"] != float64(1032192) {
		t.Fatalf("unexpected xhigh entry: %+v", xhigh)
	}

	fast := models["byom/deepseek-flash-fast"].(map[string]any)
	if fast["modelUrl"] != "gemini-api://deepseek-flash@none" || fast["maxOutputTokens"] != float64(8192) || fast["maxTokens"] != float64(1040000) || fast["supportsThinking"] != false || fast["supportsThoughtCirculation"] != false {
		t.Fatalf("unexpected fast entry: %+v", fast)
	}
	if _, hasLevel := fast["thinkingLevel"]; hasLevel {
		t.Fatalf("non-thinking fast entry must omit thinkingLevel")
	}

	// Verify groupedModels["byom/deepseek-flash"] (low, high, xhigh; default high; NO medium).
	grouped := doc["groupedModels"].(map[string]any)
	flashGroup, ok := grouped["byom/deepseek-flash"].(map[string]any)
	if !ok {
		t.Fatalf("missing groupedModels[byom/deepseek-flash]")
	}
	if flashGroup["defaultThinkingSuffix"] != "high" {
		t.Fatalf("defaultThinkingSuffix = %v, want high", flashGroup["defaultThinkingSuffix"])
	}
	levelsRaw := flashGroup["supportedThinkingLevels"].([]any)
	var suffixes []string
	for _, item := range levelsRaw {
		m := item.(map[string]any)
		suffixes = append(suffixes, m["thinkingSuffix"].(string))
	}
	wantSuffixes := []string{"low", "high", "xhigh"}
	if !slices.Equal(suffixes, wantSuffixes) {
		t.Fatalf("supportedThinkingLevels suffixes = %v, want %v (no medium)", suffixes, wantSuffixes)
	}

	// Verify agentModelSorts Recommended places native first, then DeepSeek High first among DeepSeek entries.
	sorts := doc["agentModelSorts"].([]any)
	recSort := sorts[1].(map[string]any)
	groups := recSort["groups"].([]any)
	idsRaw := groups[0].(map[string]any)["modelIds"].([]any)
	var ids []string
	for _, id := range idsRaw {
		ids = append(ids, id.(string))
	}
	wantIDs := []string{
		"gemini-4-neon-high",
		"byom/deepseek-flash-high",
		"byom/deepseek-flash-low",
		"byom/deepseek-flash-xhigh",
		"byom/deepseek-flash-fast",
	}
	if !slices.Equal(ids, wantIDs) {
		t.Fatalf("Recommended modelIds = %v, want %v", ids, wantIDs)
	}

	// Verify exported context math constants align with spec.
	if catalog.LowHighContextBudget != 966656 || catalog.ExtraContextBudget != 901120 || catalog.NonThinkingContextBudget != 1000000 {
		t.Fatalf("unexpected context budget constants")
	}
	if catalog.ThinkingCatalogMaxTokens != 1032192 || catalog.FastCatalogMaxTokens != 1040000 {
		t.Fatalf("unexpected catalog maxTokens constants")
	}
	if catalog.PlaceholderSlotMin != 334 || catalog.PlaceholderSlotMax != 365 {
		t.Fatalf("unexpected slot range constants")
	}
}

func TestInjectAvailableModelsEnableProAndDisableFastFlags(t *testing.T) {
	base := []byte(`{"models": {}, "groupedModels": {}}`)

	// Case 1: DisableFast omits -fast
	outNoFast, mutated, err := catalog.InjectAvailableModels(base, catalog.Options{DisableFast: true})
	if err != nil || !mutated {
		t.Fatalf("DisableFast inject failed: mutated=%v err=%v", mutated, err)
	}
	modelsNoFast := decodeJSONMap(t, outNoFast)["models"].(map[string]any)
	if _, ok := modelsNoFast["byom/deepseek-flash-fast"]; ok {
		t.Fatalf("byom/deepseek-flash-fast must be omitted when DisableFast=true")
	}
	if _, ok := modelsNoFast["byom/deepseek-flash-high"]; !ok {
		t.Fatalf("byom/deepseek-flash-high missing")
	}

	// Case 2: EnablePro adds text-only Pro variants (and Pro fast when DisableFast=false)
	outPro, mutated, err := catalog.InjectAvailableModels(base, catalog.Options{EnablePro: true})
	if err != nil || !mutated {
		t.Fatalf("EnablePro inject failed: mutated=%v err=%v", mutated, err)
	}
	docPro := decodeJSONMap(t, outPro)
	modelsPro := docPro["models"].(map[string]any)
	if _, ok := modelsPro["gemini-pro-orchestrator"]; ok {
		t.Fatalf("must NEVER inject gemini-pro-orchestrator even with EnablePro")
	}
	for _, key := range []string{
		"byom/deepseek-v4-pro-low",
		"byom/deepseek-v4-pro-high",
		"byom/deepseek-v4-pro-xhigh",
		"byom/deepseek-v4-pro-fast",
	} {
		entry, ok := modelsPro[key].(map[string]any)
		if !ok {
			t.Fatalf("missing Pro model %s", key)
		}
		if entry["supportsImages"] != false {
			t.Fatalf("%s must have supportsImages=false, got %v", key, entry["supportsImages"])
		}
		mimes := entry["supportedMimeTypes"].(map[string]any)
		if len(mimes) != 1 || mimes["text/plain"] != true {
			t.Fatalf("%s must support only text/plain, got %+v", key, mimes)
		}
		assertValidDeepSeekIconDetails(t, key, entry)
	}
	proHigh := modelsPro["byom/deepseek-v4-pro-high"].(map[string]any)
	if proHigh["modelUrl"] != "gemini-api://deepseek-v4-pro@high" || proHigh["maxTokens"] != float64(1032192) {
		t.Fatalf("unexpected pro-high: %+v", proHigh)
	}
	proFast := modelsPro["byom/deepseek-v4-pro-fast"].(map[string]any)
	if proFast["modelUrl"] != "gemini-api://deepseek-v4-pro@none" || proFast["maxTokens"] != float64(1040000) {
		t.Fatalf("unexpected pro-fast: %+v", proFast)
	}
	groupedPro := docPro["groupedModels"].(map[string]any)["byom/deepseek-v4-pro"].(map[string]any)
	if groupedPro["defaultThinkingSuffix"] != "high" {
		t.Fatalf("pro defaultThinkingSuffix = %v", groupedPro["defaultThinkingSuffix"])
	}
}

func TestInjectExperimentsAndAICodeConfigRespectExistingOrchestratorOnly(t *testing.T) {
	// Absent orchestrator-model-roles -> MUST NOT synthesize it; mutated == false.
	noOrchExp := []byte(`{"experimentIds":[1],"flags":[{"name":"other-flag","boolValue":true}]}`)
	out, mutated, err := catalog.InjectExperiments(noOrchExp, catalog.Options{EnablePro: true})
	if err != nil {
		t.Fatalf("InjectExperiments without orchestrator flag: %v", err)
	}
	if mutated || !bytes.Equal(out, noOrchExp) {
		t.Fatalf("expected mutated=false and untouched bytes when orchestrator-model-roles absent; got mutated=%v out=%s", mutated, out)
	}

	noOrchAI := []byte(`{"experimentConfig":{"enabledExperimentIds":[42],"experimentFlags":[{"name":"some-flag","boolValue":false}]}}`)
	out, mutated, err = catalog.InjectAICodeConfig(noOrchAI, catalog.Options{EnablePro: true})
	if err != nil {
		t.Fatalf("InjectAICodeConfig without orchestrator flag: %v", err)
	}
	if mutated || !bytes.Equal(out, noOrchAI) {
		t.Fatalf("expected mutated=false and untouched bytes when orchestrator-model-roles absent; got mutated=%v out=%s", mutated, out)
	}

	noExpCfg := []byte(`{"other":"value"}`)
	out, mutated, err = catalog.InjectAICodeConfig(noExpCfg, catalog.Options{})
	if err != nil || mutated || !bytes.Equal(out, noExpCfg) {
		t.Fatalf("expected mutated=false when experimentConfig absent; got mutated=%v err=%v", mutated, err)
	}

	// Present orchestrator-model-roles in /v1internal:listExperiments -> append DeepSeek keeping native first.
	withOrchExp := []byte(`{
		"experimentIds": [123],
		"flags": [
			{"name": "other-flag", "boolValue": true},
			{"name": "orchestrator-model-roles", "stringValue": "{\"orchestrators\":[\"gemini-4-neon\"],\"executors\":[\"gemini-4-hydrogen\",\"claude-sonnet-5-5\"]}"}
		]
	}`)
	out, mutated, err = catalog.InjectExperiments(withOrchExp, catalog.Options{EnablePro: true})
	if err != nil || !mutated {
		t.Fatalf("InjectExperiments with orchestrator flag failed: mutated=%v err=%v", mutated, err)
	}
	docExp := decodeJSONMap(t, out)
	flags := docExp["flags"].([]any)
	rolesStr := flags[1].(map[string]any)["stringValue"].(string)
	var roles struct {
		Orchestrators []string `json:"orchestrators"`
		Executors     []string `json:"executors"`
	}
	if err := json.Unmarshal([]byte(rolesStr), &roles); err != nil {
		t.Fatalf("unmarshal updated roles: %v", err)
	}
	if !slices.Equal(roles.Orchestrators, []string{"gemini-4-neon", "byom/deepseek-flash", "byom/deepseek-v4-pro"}) {
		t.Fatalf("orchestrators = %v", roles.Orchestrators)
	}
	if !slices.Equal(roles.Executors, []string{"gemini-4-hydrogen", "claude-sonnet-5-5", "byom/deepseek-flash", "byom/deepseek-v4-pro"}) {
		t.Fatalf("executors = %v", roles.Executors)
	}

	// Present in /v1alpha:fetchConfig -> append only flash when EnablePro=false.
	withOrchAI := []byte(`{
		"experimentConfig": {
			"enabledExperimentIds": [42],
			"experimentFlags": [
				{"name": "orchestrator-model-roles", "stringValue": "{\"orchestrators\":[\"gemini-4-neon\"],\"executors\":[\"gemini-4-hydrogen\"]}"}
			]
		}
	}`)
	out, mutated, err = catalog.InjectAICodeConfig(withOrchAI, catalog.Options{EnablePro: false})
	if err != nil || !mutated {
		t.Fatalf("InjectAICodeConfig with orchestrator flag failed: mutated=%v err=%v", mutated, err)
	}
	docAI := decodeJSONMap(t, out)
	expFlags := docAI["experimentConfig"].(map[string]any)["experimentFlags"].([]any)
	rolesStrAI := expFlags[0].(map[string]any)["stringValue"].(string)
	if err := json.Unmarshal([]byte(rolesStrAI), &roles); err != nil {
		t.Fatalf("unmarshal AI roles: %v", err)
	}
	if !slices.Equal(roles.Orchestrators, []string{"gemini-4-neon", "byom/deepseek-flash"}) {
		t.Fatalf("AI orchestrators = %v", roles.Orchestrators)
	}
	if !slices.Equal(roles.Executors, []string{"gemini-4-hydrogen", "byom/deepseek-flash"}) {
		t.Fatalf("AI executors = %v", roles.Executors)
	}

	// Already present -> mutated == false (idempotent).
	out2, mutated2, err := catalog.InjectAICodeConfig(out, catalog.Options{EnablePro: false})
	if err != nil || mutated2 || !bytes.Equal(out2, out) {
		t.Fatalf("expected idempotent mutated=false when already injected; got mutated=%v err=%v", mutated2, err)
	}
}

func TestInjectAvailableModelsCreatesMissingGroupingAndSorts(t *testing.T) {
	out, mutated, err := catalog.InjectAvailableModels([]byte(`{"models":{}}`), catalog.Options{})
	if err != nil || !mutated {
		t.Fatalf("minimal catalog injection failed: mutated=%v err=%v", mutated, err)
	}
	doc := decodeJSONMap(t, out)
	if _, ok := doc["groupedModels"].(map[string]any)["byom/deepseek-flash"]; !ok {
		t.Fatalf("expected groupedModels created when missing")
	}
	sorts, ok := doc["agentModelSorts"].([]any)
	if !ok || len(sorts) != 1 {
		t.Fatalf("expected agentModelSorts created when missing, got %+v", doc["agentModelSorts"])
	}
}

func assertValidDeepSeekIconDetails(t *testing.T, modelKey string, entry map[string]any) {
	t.Helper()
	iconDetails, ok := entry["iconDetails"].(map[string]any)
	if !ok || iconDetails == nil {
		t.Fatalf("%s missing iconDetails", modelKey)
	}
	wantURI := catalog.DeepSeekIconDataURI()
	const prefix = "data:image/svg+xml;base64,"
	for _, field := range []string{"uri", "darkUri"} {
		uri, _ := iconDetails[field].(string)
		if uri != wantURI {
			t.Fatalf("%s iconDetails.%s = %q, want %q", modelKey, field, uri, wantURI)
		}
		if !strings.HasPrefix(uri, prefix) {
			t.Fatalf("%s iconDetails.%s missing prefix %q", modelKey, field, prefix)
		}
		if strings.ContainsAny(uri, " \t\r\n") {
			t.Fatalf("%s iconDetails.%s must not contain whitespace", modelKey, field)
		}
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
		if err != nil {
			t.Fatalf("%s iconDetails.%s invalid base64: %v", modelKey, field, err)
		}
		svg := string(decoded)
		if !strings.HasPrefix(svg, "<svg ") || !strings.HasSuffix(svg, "</svg>") || !strings.Contains(svg, "#4D6BFE") {
			t.Fatalf("%s iconDetails.%s decoded unexpected SVG payload", modelKey, field)
		}
	}
}
