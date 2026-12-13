// Package model resolves external model IDs against the Codex model catalog.
package model

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/Aotricx/Clodex/internal/catalog"
)

const (
	fastSuffix          = "fast"
	fastServiceTier     = "priority"
	claudeCarrierPrefix = "anthropic-clodex-"
	claudeCarrierSuffix = "[1m]"
	lowBudgetMax        = 2048
	mediumBudgetMax     = 8192
	highBudgetMax       = 16384
	xhighBudgetMax      = 32768
	maxBudgetMax        = 65536
)

// thinkingBudgetTierOrder is owner-approved vocabulary for ranking thinking
// budget thresholds and finding lower tiers. It is not an effort allowlist;
// every supported effort still comes from catalog.Model.SupportedReasoningLevels.
var thinkingBudgetTierOrder = []string{"low", "medium", "high", "xhigh", "max", "ultra"}

var contextWindowMarker = regexp.MustCompile(`(?i)\[(?:1|2)m\]`)

// Selection is one catalog-validated backend model choice.
type Selection struct {
	Model        catalog.Model
	Effort       string
	Fast         bool
	ServiceTier  string
	effortPinned bool
}

// CanonicalID returns the fully explicit catalog ID represented by Selection.
func (s Selection) CanonicalID() string {
	id := s.Model.Slug
	if s.Effort != "" {
		id += ":" + s.Effort
	}
	if s.Fast {
		id += ":fast"
	}
	return id
}

// ResponsesEffort resolves Codex presets without changing the selected Claude ID.
func (s Selection) ResponsesEffort() string {
	switch s.Effort {
	case "persistent":
		return "disabled"
	case "ultra":
		preferred := s.Model.MultiAgentReasoningEffort
		if preferred != "" && preferred != "ultra" && supportsEffort(s.Model, preferred) {
			return preferred
		}
		return "max"
	default:
		return s.Effort
	}
}

// LauncherID keeps explicit effort pins while letting Claude Code send its own
// effort for models selected without a suffix.
func (s Selection) LauncherID() string {
	if !s.effortPinned {
		s.Effort = ""
	}
	return ClaudeCodeID(s.CanonicalID())
}

// ClaudeCarrierID mechanically wraps one canonical Clodex ID in a model name
// Claude Code discovers and treats as one-million-context capable. The actual
// auto-compaction window remains the catalog context supplied separately.
func ClaudeCarrierID(canonicalID string) string {
	return claudeCarrierPrefix + stripContextWindowMarkers(canonicalID) + claudeCarrierSuffix
}

// ClaudeCodeID is the model name Clodex's launcher sets in Claude Code's
// environment. Current Claude Code builds strip [1m] themselves and no longer
// require an anthropic- prefix for unknown-model discovery.
func ClaudeCodeID(canonicalID string) string {
	return stripContextWindowMarkers(canonicalID) + claudeCarrierSuffix
}

// CanonicalIDFromClaudeCarrier reverses ClaudeCarrierID. It performs no model
// policy; Resolve still parses and validates the recovered ID against catalog.
func CanonicalIDFromClaudeCarrier(carrierID string) (string, bool) {
	id := stripContextWindowMarkers(carrierID)
	if !strings.HasPrefix(id, claudeCarrierPrefix) {
		return "", false
	}
	canonical := strings.TrimPrefix(id, claudeCarrierPrefix)
	if canonical == "" {
		return "", false
	}
	return canonical, true
}

func stripContextWindowMarkers(id string) string {
	if !strings.Contains(id, "[") {
		return id
	}
	return contextWindowMarker.ReplaceAllString(id, "")
}

func normalizeExternalID(id string) string {
	stripped := stripContextWindowMarkers(id)
	if canonical, ok := CanonicalIDFromClaudeCarrier(stripped); ok {
		return canonical
	}
	return stripped
}

type parsedID struct {
	slug   string
	effort string
	fast   bool
}

// Resolve selects a model and effort without applying model policy or aliases.
// Positive thinking budgets map to low through ultra at inclusive boundaries
// 2048, 8192, 16384, 32768, and 65536 tokens. Unsupported budget tiers project
// downward onto efforts advertised by the selected model.
func Resolve(cat catalog.Catalog, requestedID, defaultID string, thinkingBudget int) (Selection, error) {
	return ResolveWithEffort(cat, requestedID, defaultID, "", thinkingBudget)
}

// ResolveWithEffort also accepts the request-level effort. An explicit model
// suffix takes precedence, then the request-level effort, the configured alias
// default, and finally the thinking budget or catalog default.
func ResolveWithEffort(cat catalog.Catalog, requestedID, defaultID, requestEffort string, thinkingBudget int) (Selection, error) {
	configured, defaultModel, err := resolveDefault(cat, defaultID)
	if err != nil {
		return Selection{}, err
	}
	requested, err := parseID(normalizeExternalID(requestedID))
	if err != nil {
		return Selection{}, fmt.Errorf("invalid requested model ID %q: %w", requestedID, err)
	}
	selectedModel, recognized := cat.Find(requested.slug)
	fallback := !recognized && strings.HasPrefix(requested.slug, "claude-")
	if fallback {
		selectedModel = defaultModel
	} else if !recognized {
		return Selection{}, fmt.Errorf("requested model %q is not present in catalog", requested.slug)
	}

	effort := requested.effort
	if effort == "" {
		effort = requestEffort
	}
	if effort == "" && fallback {
		effort = configured.effort
	}
	if effort == "" && thinkingBudget > 0 {
		effort, err = effortForBudget(selectedModel, thinkingBudget)
		if err != nil {
			return Selection{}, err
		}
	}
	if effort == "" {
		effort = selectedModel.DefaultReasoningLevel
	}
	if !supportsEffort(selectedModel, effort) {
		return Selection{}, fmt.Errorf("model %q does not support effort %q", selectedModel.Slug, effort)
	}

	effectiveFast := requested.fast || fallback && configured.fast
	selection := Selection{
		Model: selectedModel, Effort: effort, Fast: effectiveFast,
		effortPinned: requested.effort != "" || fallback && configured.effort != "",
	}
	if selection.Fast {
		if err := validateFast(selectedModel); err != nil {
			return Selection{}, fmt.Errorf("model %q: %w", selectedModel.Slug, err)
		}
		selection.ServiceTier = fastServiceTier
	}
	return selection, nil
}

// ResolveConfiguredDefault validates an explicit default or chooses the
// highest-priority visible model when the built-in model is unavailable.
func ResolveConfiguredDefault(cat catalog.Catalog, defaultID string, explicit bool) (string, error) {
	_, _, err := resolveDefault(cat, defaultID)
	if err == nil {
		return defaultID, nil
	}
	if explicit {
		return "", err
	}
	configured, parseErr := parseID(normalizeExternalID(defaultID))
	if parseErr != nil {
		return "", err
	}
	if _, found := cat.Find(configured.slug); found {
		return "", err
	}
	var best catalog.Model
	for _, candidate := range cat.Models {
		if candidate.Visibility != "hide" && (best.Slug == "" || candidate.Priority < best.Priority) {
			best = candidate
		}
	}
	if best.Slug == "" {
		return "", err
	}
	return best.Slug, nil
}

func resolveDefault(cat catalog.Catalog, defaultID string) (parsedID, catalog.Model, error) {
	configured, err := parseID(normalizeExternalID(defaultID))
	if err != nil {
		return parsedID{}, catalog.Model{}, fmt.Errorf("invalid default model ID %q: %w", defaultID, err)
	}
	defaultModel, ok := cat.Find(configured.slug)
	if !ok {
		return parsedID{}, catalog.Model{}, fmt.Errorf("default model %q is not present in catalog", configured.slug)
	}
	if configured.effort != "" && !supportsEffort(defaultModel, configured.effort) {
		return parsedID{}, catalog.Model{}, fmt.Errorf("default model %q does not support effort %q", configured.slug, configured.effort)
	}
	if configured.fast {
		if err := validateFast(defaultModel); err != nil {
			return parsedID{}, catalog.Model{}, fmt.Errorf("default model %q: %w", configured.slug, err)
		}
	}

	return configured, defaultModel, nil
}

// NearestSupportedFloor returns the highest catalog-advertised effort strictly
// below rejected. It supports the one-time backend effort-quirk retry and never
// returns the rejected level itself.
func NearestSupportedFloor(model catalog.Model, rejected string) (string, error) {
	rejectedRank, ok := effortRank(rejected)
	if !ok {
		return "", fmt.Errorf("cannot floor unknown effort %q", rejected)
	}
	bestRank := -1
	best := ""
	for _, level := range model.SupportedReasoningLevels {
		rank, known := effortRank(level.Effort)
		if known && rank < rejectedRank && rank > bestRank {
			bestRank = rank
			best = level.Effort
		}
	}
	if best == "" {
		return "", fmt.Errorf("model %q has no supported effort below %q", model.Slug, rejected)
	}
	return best, nil
}

func parseID(value string) (parsedID, error) {
	if value == "" {
		return parsedID{}, errors.New("model ID must not be empty")
	}
	if strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return parsedID{}, errors.New("model ID must not contain whitespace")
	}
	parts := strings.Split(value, ":")
	if len(parts) > 3 {
		return parsedID{}, errors.New("expected slug[:effort][:fast]")
	}
	for _, part := range parts {
		if part == "" {
			return parsedID{}, errors.New("model ID components must not be empty")
		}
	}
	parsed := parsedID{slug: parts[0]}
	if len(parts) == 1 {
		return parsed, nil
	}
	if len(parts) == 2 {
		if parts[1] == fastSuffix {
			parsed.fast = true
		} else {
			parsed.effort = parts[1]
		}
		return parsed, nil
	}
	if parts[1] == fastSuffix || parts[2] != fastSuffix {
		return parsedID{}, errors.New("fast must be the final suffix after an effort")
	}
	parsed.effort = parts[1]
	parsed.fast = true
	return parsed, nil
}

func supportsEffort(model catalog.Model, effort string) bool {
	for _, level := range model.SupportedReasoningLevels {
		if level.Effort == effort {
			return true
		}
	}
	return false
}

func validateFast(model catalog.Model) error {
	hasFast := false
	for _, tier := range model.AdditionalSpeedTiers {
		if tier == fastSuffix {
			hasFast = true
			break
		}
	}
	hasPriority := false
	for _, tier := range model.ServiceTiers {
		if tier.ID == fastServiceTier {
			hasPriority = true
			break
		}
	}
	if !hasFast || !hasPriority {
		return errors.New("fast requires advertised fast speed and priority service tiers")
	}
	return nil
}

func effortForBudget(model catalog.Model, budget int) (string, error) {
	target := "ultra"
	switch {
	case budget <= lowBudgetMax:
		target = "low"
	case budget <= mediumBudgetMax:
		target = "medium"
	case budget <= highBudgetMax:
		target = "high"
	case budget <= xhighBudgetMax:
		target = "xhigh"
	case budget <= maxBudgetMax:
		target = "max"
	}
	targetRank, _ := effortRank(target)
	bestRank := -1
	lowestRank := len(thinkingBudgetTierOrder)
	best := ""
	lowest := ""
	for _, level := range model.SupportedReasoningLevels {
		rank, known := effortRank(level.Effort)
		if !known {
			continue
		}
		if rank < lowestRank {
			lowestRank = rank
			lowest = level.Effort
		}
		if rank <= targetRank && rank > bestRank {
			bestRank = rank
			best = level.Effort
		}
	}
	if best != "" {
		return best, nil
	}
	if lowest != "" {
		return lowest, nil
	}
	return "", fmt.Errorf("model %q has no rankable reasoning efforts for thinking budget", model.Slug)
}

func effortRank(effort string) (int, bool) {
	for rank, candidate := range thinkingBudgetTierOrder {
		if candidate == effort {
			return rank, true
		}
	}
	return 0, false
}
