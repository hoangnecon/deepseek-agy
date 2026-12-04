package catalog

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

//go:embed deepseek.svg
var deepSeekIconSVG []byte

// deepSeekIconDataURI is a whitespace-free data:image/svg+xml;base64 URI accepted by
// Antigravity's model picker iconDetails validator for both light and dark themes.
var deepSeekIconDataURI = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(bytes.TrimSpace(deepSeekIconSVG))

// DeepSeekIconDataURI returns the embedded DeepSeek SVG icon as a base64 data URI.
func DeepSeekIconDataURI() string {
	return deepSeekIconDataURI
}

const (
	PlaceholderSlotMin = 334
	PlaceholderSlotMax = 365

	LowHighContextBudget     = 966656
	ExtraContextBudget       = 901120
	NonThinkingContextBudget = 1000000

	ThinkingCatalogMaxTokens = 1032192
	FastCatalogMaxTokens     = 1040000

	fastMaxOutputTokens = 8192
)

// Options controls optional DeepSeek model variants exposed in Antigravity's catalog.
type Options struct {
	EnablePro   bool
	DisableFast bool
}

type modelFamily struct {
	wireID         string
	alias          string
	displayName    string
	supportsImages bool
}

type thinkingVariant struct {
	suffix          string
	display         string
	levelNum        int
	maxOutputTokens int
	catalogMaxTok   int
}

var thinkingVariants = []thinkingVariant{
	{suffix: "low", display: "Low", levelNum: 1, maxOutputTokens: 65536, catalogMaxTok: ThinkingCatalogMaxTokens},
	{suffix: "high", display: "High", levelNum: 3, maxOutputTokens: 65536, catalogMaxTok: ThinkingCatalogMaxTokens},
	{suffix: "xhigh", display: "Extra", levelNum: 4, maxOutputTokens: 131072, catalogMaxTok: ThinkingCatalogMaxTokens},
}

func enabledFamilies(opts Options) []modelFamily {
	families := []modelFamily{
		{
			wireID:         "deepseek-flash",
			alias:          "deepseek-flash",
			displayName:    "DeepSeek V4.1 Flash",
			supportsImages: true,
		},
	}
	if opts.EnablePro {
		families = append(families, modelFamily{
			wireID:         "deepseek-v4-pro",
			alias:          "deepseek-v4-pro",
			displayName:    "DeepSeek V4 Pro",
			supportsImages: false,
		})
	}
	return families
}

// InjectAvailableModels augments a CloudCode /v1internal:fetchAvailableModels JSON payload
// with DeepSeek V4.1 Flash (and optional DeepSeek V4 Pro) grouped thinking and fast entries.
// It never injects synthetic orchestrator unlocks such as gemini-pro-orchestrator.
func InjectAvailableModels(rawBody []byte, opts Options) ([]byte, bool, error) {
	var doc map[string]any
	if err := json.Unmarshal(rawBody, &doc); err != nil {
		return rawBody, false, err
	}
	if doc == nil {
		return rawBody, false, fmt.Errorf("catalog JSON root is null")
	}

	modelsMap, ok := doc["models"].(map[string]any)
	if !ok || modelsMap == nil {
		modelsMap = map[string]any{}
		doc["models"] = modelsMap
	}

	groupedMap, ok := doc["groupedModels"].(map[string]any)
	if !ok || groupedMap == nil {
		groupedMap = map[string]any{}
		doc["groupedModels"] = groupedMap
	}

	usedSlots := collectUsedSlots(modelsMap)
	nextSlot := PlaceholderSlotMin
	allocSlot := func(existingKey string) string {
		if existing, ok := modelsMap[existingKey].(map[string]any); ok {
			if slot, _ := existing["model"].(string); slot != "" {
				return slot
			}
		}
		for nextSlot <= PlaceholderSlotMax {
			slot := fmt.Sprintf("MODEL_PLACEHOLDER_M%d", nextSlot)
			nextSlot++
			if !usedSlots[slot] {
				usedSlots[slot] = true
				return slot
			}
		}
		return ""
	}

	var addedKeys []string
	for _, fam := range enabledFamilies(opts) {
		baseKey := "byom/" + fam.alias
		var groupLevels []map[string]any
		var variantKeys []string
		highIdx := -1

		for _, v := range thinkingVariants {
			variantKey := baseKey + "-" + v.suffix
			slot := allocSlot(variantKey)
			if slot == "" {
				break
			}
			modelsMap[variantKey] = buildModelEntry(
				slot,
				fam,
				fmt.Sprintf("%s (%s)", fam.displayName, v.display),
				v.suffix,
				true,
				v.levelNum,
				v.maxOutputTokens,
				v.catalogMaxTok,
			)
			if v.suffix == "high" {
				highIdx = len(variantKeys)
			}
			variantKeys = append(variantKeys, variantKey)
			groupLevels = append(groupLevels, map[string]any{
				"thinkingSuffix":      v.suffix,
				"thinkingDisplayName": v.display,
			})
		}

		if highIdx >= 0 {
			addedKeys = append(addedKeys, variantKeys[highIdx])
			for i, k := range variantKeys {
				if i != highIdx {
					addedKeys = append(addedKeys, k)
				}
			}
		} else {
			addedKeys = append(addedKeys, variantKeys...)
		}

		if len(groupLevels) > 0 {
			groupedMap[baseKey] = map[string]any{
				"displayName":             fam.displayName,
				"defaultThinkingSuffix":   "high",
				"supportedThinkingLevels": groupLevels,
			}
		}

		if !opts.DisableFast {
			fastKey := baseKey + "-fast"
			if slot := allocSlot(fastKey); slot != "" {
				modelsMap[fastKey] = buildModelEntry(
					slot,
					fam,
					fam.displayName+" (No Thinking)",
					"none",
					false,
					0,
					fastMaxOutputTokens,
					FastCatalogMaxTokens,
				)
				addedKeys = append(addedKeys, fastKey)
			}
		}
	}

	if len(addedKeys) == 0 {
		return rawBody, false, nil
	}

	appendToAgentModelSorts(doc, addedKeys)

	out, err := json.Marshal(doc)
	if err != nil {
		return rawBody, false, err
	}
	return out, true, nil
}

// InjectExperiments augments an existing "orchestrator-model-roles" flag inside
// CloudCode /v1internal:listExperiments `doc["flags"]`. If the flag is absent,
// it returns rawBody with mutated=false without synthesizing entitlements.
func InjectExperiments(rawBody []byte, opts Options) ([]byte, bool, error) {
	var doc map[string]any
	if err := json.Unmarshal(rawBody, &doc); err != nil {
		return rawBody, false, err
	}
	if doc == nil {
		return rawBody, false, nil
	}
	flags, ok := doc["flags"].([]any)
	if !ok || !injectOrchestratorFlagList(flags, opts) {
		return rawBody, false, nil
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return rawBody, false, err
	}
	return out, true, nil
}

// InjectAICodeConfig augments an existing "orchestrator-model-roles" flag inside
// AICode /v1alpha:fetchConfig `doc["experimentConfig"]["experimentFlags"]`. If the
// flag is absent, it returns rawBody with mutated=false without synthesizing entitlements.
func InjectAICodeConfig(rawBody []byte, opts Options) ([]byte, bool, error) {
	var doc map[string]any
	if err := json.Unmarshal(rawBody, &doc); err != nil {
		return rawBody, false, err
	}
	if doc == nil {
		return rawBody, false, nil
	}
	expCfg, ok := doc["experimentConfig"].(map[string]any)
	if !ok || expCfg == nil {
		return rawBody, false, nil
	}
	flags, ok := expCfg["experimentFlags"].([]any)
	if !ok || !injectOrchestratorFlagList(flags, opts) {
		return rawBody, false, nil
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return rawBody, false, err
	}
	return out, true, nil
}

func collectUsedSlots(modelsMap map[string]any) map[string]bool {
	used := make(map[string]bool)
	for _, v := range modelsMap {
		if entry, ok := v.(map[string]any); ok {
			if slot, _ := entry["model"].(string); slot != "" {
				used[slot] = true
			}
		}
	}
	return used
}

func buildModelEntry(
	slot string,
	fam modelFamily,
	displayName string,
	effortSuffix string,
	thinking bool,
	thinkingLevel int,
	maxOutputTokens int,
	catalogMaxTokens int,
) map[string]any {
	mimeTypes := map[string]bool{
		"text/plain": true,
	}
	if fam.supportsImages {
		mimeTypes["image/png"] = true
		mimeTypes["image/jpeg"] = true
		mimeTypes["image/webp"] = true
		mimeTypes["image/gif"] = true
	}

	entry := map[string]any{
		"model":                      slot,
		"displayName":                displayName,
		"modelUrl":                   "gemini-api://" + fam.wireID + "@" + effortSuffix,
		"maxTokens":                  catalogMaxTokens,
		"maxOutputTokens":            maxOutputTokens,
		"recommended":                true,
		"supportsThinking":           thinking,
		"supportsThoughtCirculation": thinking,
		"supportsImages":             fam.supportsImages,
		"supportsVideo":              false,
		"supportsPdf":                false,
		"supportedMimeTypes":         mimeTypes,
		"apiProvider":                "API_PROVIDER_GOOGLE_GEMINI",
		"modelProvider":              "MODEL_PROVIDER_GOOGLE",
		"toolFormatterType":          "TOOL_FORMATTER_TYPE_NONE",
		"quotaInfo": map[string]any{
			"remainingFraction": 1.0,
		},
		"iconDetails": map[string]any{
			"uri":     deepSeekIconDataURI,
			"darkUri": deepSeekIconDataURI,
		},
	}
	if thinking {
		entry["thinkingLevel"] = thinkingLevel
	}
	return entry
}

func appendToAgentModelSorts(doc map[string]any, keys []string) {
	sorts, ok := doc["agentModelSorts"].([]any)
	if !ok || len(sorts) == 0 {
		doc["agentModelSorts"] = []any{
			map[string]any{
				"displayName": "Recommended",
				"groups": []any{
					map[string]any{
						"displayName": "Models",
						"modelIds":    toAnySlice(keys),
					},
				},
			},
		}
		return
	}

	targetIdx := 0
	for i, item := range sorts {
		if m, ok := item.(map[string]any); ok {
			if dn, _ := m["displayName"].(string); strings.EqualFold(dn, "recommended") {
				targetIdx = i
				break
			}
		}
	}

	sortObj, ok := sorts[targetIdx].(map[string]any)
	if !ok || sortObj == nil {
		return
	}
	groups, ok := sortObj["groups"].([]any)
	if !ok || len(groups) == 0 {
		sortObj["groups"] = []any{
			map[string]any{
				"displayName": "Models",
				"modelIds":    toAnySlice(keys),
			},
		}
		return
	}
	g0, ok := groups[0].(map[string]any)
	if !ok || g0 == nil {
		return
	}

	existing, _ := g0["modelIds"].([]any)
	seen := make(map[string]bool, len(existing))
	for _, item := range existing {
		if s, ok := item.(string); ok {
			seen[s] = true
		}
	}
	for _, k := range keys {
		if !seen[k] {
			existing = append(existing, k)
			seen[k] = true
		}
	}
	g0["modelIds"] = existing
}

func toAnySlice(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

func injectOrchestratorFlagList(flags []any, opts Options) bool {
	var targetFlag map[string]any
	for _, item := range flags {
		if f, ok := item.(map[string]any); ok && f["name"] == "orchestrator-model-roles" {
			targetFlag = f
			break
		}
	}
	if targetFlag == nil {
		return false
	}

	rawRoles, ok := targetFlag["stringValue"].(string)
	if !ok || strings.TrimSpace(rawRoles) == "" {
		return false
	}

	var roles struct {
		Orchestrators []string `json:"orchestrators"`
		Executors     []string `json:"executors"`
	}
	if err := json.Unmarshal([]byte(rawRoles), &roles); err != nil {
		return false
	}

	addKeys := make([]string, 0, 2)
	for _, fam := range enabledFamilies(opts) {
		addKeys = append(addKeys, "byom/"+fam.alias)
	}

	newOrch, orchAdded := appendUniqueStrings(roles.Orchestrators, addKeys)
	newExec, execAdded := appendUniqueStrings(roles.Executors, addKeys)
	if !orchAdded && !execAdded {
		return false
	}
	roles.Orchestrators = newOrch
	roles.Executors = newExec

	encoded, err := json.Marshal(roles)
	if err != nil {
		return false
	}
	targetFlag["stringValue"] = string(encoded)
	return true
}

func appendUniqueStrings(dst, add []string) ([]string, bool) {
	if dst == nil {
		dst = []string{}
	}
	changed := false
	for _, item := range add {
		if !slices.Contains(dst, item) {
			dst = append(dst, item)
			changed = true
		}
	}
	return dst, changed
}
