package rpc

import (
	"os/exec"
	"runtime"
	"time"

	"yardr.dev/yardr/internal/agents"
	"yardr.dev/yardr/internal/limits"
	"yardr.dev/yardr/internal/store"
)

var providerInstalled = func(kind string) bool {
	_, err := exec.LookPath(agents.Executable(kind))
	return err == nil
}

var providerGOOS = runtime.GOOS
var providerGOARCH = runtime.GOARCH

var providerFetch = func(h store.Harness) bool {
	return h.Fetch.For(providerGOOS, providerGOARCH, "") != nil
}

// ProvidersBoard lists the harness kinds and where this yard uses them, and
// the maker of each provider word a source maps a kind to.
type ProvidersBoard struct {
	Kinds     []ProviderKind `json:"kinds"`
	Providers []ProviderName `json:"providers"`
}

// ProviderName is a provider word a source's limits table maps a kind to, and
// the maker a client shows for it, the word being its fallback.
type ProviderName struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// ProviderKind describes one harness kind and every place it is used.
type ProviderKind struct {
	Kind          string        `json:"kind"`
	Label         string        `json:"label"`
	Provider      string        `json:"provider"`
	Installed     bool          `json:"installed"`
	Fetch         bool          `json:"fetch"`
	Ways          []string      `json:"ways"`
	SignedIn      string        `json:"signed_in"`
	InUse         bool          `json:"in_use"`
	Groups        []ProviderUse `json:"groups"`
	Crew          []ProviderUse `json:"crew"`
	Models        []string      `json:"models"`
	ModelsUnknown string        `json:"models_unknown"`
	ModelsEarlier string        `json:"models_earlier"`
	// Lists are the kept lists of the kind's models, each with whom it is for.
	Lists []agents.ListedModels `json:"lists"`
	// Efforts, Presets and Offers are what the kind's harness file says it can
	// be set to, in the file's order: for a menu, which shows Offers where no
	// lister ran for Models.
	Efforts []string         `json:"efforts"`
	Presets []ProviderPreset `json:"presets"`
	Offers  []string         `json:"offers"`
}

// ProviderPreset is a permission preset of a harness kind. Strong says that a
// session started with it never stops to ask.
type ProviderPreset struct {
	Label       string `json:"label"`
	Description string `json:"description"`
	Strong      bool   `json:"strong"`
}

// ProviderUse names a group or crew member, the model it requests and the
// provider it burns, which is empty where nothing says. Unlisted are its
// settings, model or effort, that its list of models lacks.
type ProviderUse struct {
	Name     string   `json:"name"`
	Model    string   `json:"model"`
	Provider string   `json:"provider"`
	Routed   bool     `json:"routed"`
	Unlisted []string `json:"unlisted"`
}

// ProviderStatusBoard is what the store holds of the yard's providers: the
// usage windows the daemon last told of each, which source answers for each
// harness kind, the groups that are paused and the logins that were
// lost. Every list is an array, empty where there is nothing to say.
type ProviderStatusBoard struct {
	Limits    []ProviderLimits     `json:"limits"`
	Kinds     []ProviderKindSource `json:"kinds"`
	Paused    []PausedGroup        `json:"paused"`
	SignedOut []SignedOutKind      `json:"signed_out"`
}

// ProviderLimits is the latest answer the daemon told of one provider read
// under one login: its plan and windows, or why it gave none.
type ProviderLimits struct {
	Source   string          `json:"source"`
	Provider string          `json:"provider"`
	Login    string          `json:"login"`
	At       time.Time       `json:"at"`
	Plan     string          `json:"plan"`
	Windows  []limits.Window `json:"windows"`
	Unknown  string          `json:"unknown"`
}

// ProviderKindSource is the source and provider that say the limits of a
// harness kind, or, with neither, why none does.
type ProviderKindSource struct {
	Kind     string `json:"kind"`
	Source   string `json:"source"`
	Provider string `json:"provider"`
	Unknown  string `json:"unknown"`
}

// PausedGroup is a group that starts agents and may start none (its limit
// is 0), with the harness kind its agents are and the limit provider on
// gives it back (0 where nothing is remembered, and on gives 1).
type PausedGroup struct {
	Group       string `json:"group"`
	Kind        string `json:"kind"`
	PausedLimit int    `json:"paused_limit,omitempty"`
}

// SignedOutKind is a login of a harness kind that was lost: when its harness
// last met a nudge saying it is not logged in, and which crew member or
// group's session it was. Login is the word ProviderLimits has for it.
type SignedOutKind struct {
	Kind  string    `json:"kind"`
	Login string    `json:"login"`
	At    time.Time `json:"at"`
	Crew  string    `json:"crew"`
	Group string    `json:"group"`
}
