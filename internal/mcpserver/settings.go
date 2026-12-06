package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"messwa/internal/config"
	"messwa/internal/store"
)

// Settings returns the settings saved on the dashboard. Keys without a value
// come from config.toml.
func (s *Server) Settings(ctx context.Context) (config.Settings, error) {
	saved, _, err := s.SettingsWithVersion(ctx)
	return saved, err
}

// SettingsWithVersion returns the saved settings and their monotonic version
// from a single read-only SQLite transaction.
func (s *Server) SettingsWithVersion(ctx context.Context) (config.Settings, int64, error) {
	if s.st == nil {
		return config.Settings{}, 0, nil
	}
	saved, v, err := s.st.Settings(ctx)
	return config.Settings(saved), v, err
}

// SaveSettings replaces the saved settings with all after checking them
// against config.toml, and makes them live. by is the user saving them.
// Nothing changes when they don't check out.
func (s *Server) SaveSettings(ctx context.Context, all config.Settings, by int64) error {
	if s.st == nil {
		return errors.New("no database")
	}
	s.settingsMu.Lock()
	_, shared, err := s.saveSettingsLocked(ctx, all, by, nil)
	fanout := s.ApplySharedSettings
	s.settingsMu.Unlock()
	if err == nil && fanout != nil {
		fanout(shared)
	}
	return err
}

// SaveSettingsOnly replaces the saved settings that owns claims with set,
// keeping every other saved key that still fits config.toml and dropping any
// stale ones. Every key in set must be one owns claims. Nothing changes when
// the merged settings fail validation.
func (s *Server) SaveSettingsOnly(ctx context.Context, set config.Settings, owns func(key string) bool, by int64) error {
	if s.st == nil {
		return errors.New("no database")
	}
	for k := range set {
		if !owns(k) {
			return fmt.Errorf("setting %q isn't saved here", k)
		}
	}
	s.settingsMu.Lock()
	saved, ver, err := s.st.Settings(ctx)
	if err != nil {
		s.settingsMu.Unlock()
		return err
	}
	unowned := make(config.Settings, len(saved))
	for k, v := range saved {
		if !owns(k) {
			unowned[k] = v
		}
	}
	var skipped map[string]error
	if len(unowned) > 0 {
		base := *s.cfg.File()
		skipped = base.ApplySaved(unowned)
	}
	merged := make(config.Settings, len(unowned)-len(skipped)+len(set))
	for k, v := range unowned {
		if skipped[k] != nil {
			continue
		}
		merged[k] = v
	}
	for k, v := range set {
		merged[k] = v
	}
	_, shared, err := s.saveSettingsLocked(ctx, merged, by, &ver)
	fanout := s.ApplySharedSettings
	s.settingsMu.Unlock()
	if err != nil {
		return err
	}
	if fanout != nil {
		fanout(shared)
	}
	for k, err := range skipped {
		slog.Warn("dropping a setting saved on the dashboard; it no longer fits config.toml", "key", k, "err", err)
	}
	return nil
}

// PatchSettings updates a subset of owned keys (setting set and resetting reset
// back to config.toml defaults) while preserving all other saved keys. When
// ifVersion is non-nil, the update is rejected with store.ErrConflictRevision
// if the store's current version differs, returning the latest version.
func (s *Server) PatchSettings(ctx context.Context, set config.Settings, reset []string, owns func(key string) bool, by int64, ifVersion *int64) (int64, error) {
	if s.st == nil {
		return 0, errors.New("no database")
	}
	for k := range set {
		if !owns(k) {
			return 0, fmt.Errorf("setting %q isn't saved here", k)
		}
	}
	for _, k := range reset {
		if !owns(k) {
			return 0, fmt.Errorf("setting %q isn't saved here", k)
		}
	}
	s.settingsMu.Lock()
	saved, curVer, err := s.st.Settings(ctx)
	if err != nil {
		s.settingsMu.Unlock()
		return 0, err
	}
	if ifVersion != nil && *ifVersion != curVer {
		s.settingsMu.Unlock()
		return curVer, fmt.Errorf("%w: settings changed (version is %d, expected %d)", store.ErrConflictRevision, curVer, *ifVersion)
	}
	// Preserve valid existing keys (dropping stale ones that no longer fit config.toml).
	existing := make(config.Settings, len(saved))
	for k, v := range saved {
		existing[k] = v
	}
	var skipped map[string]error
	if len(existing) > 0 {
		base := *s.cfg.File()
		skipped = base.ApplySaved(existing)
	}
	merged := make(config.Settings, len(existing)+len(set))
	for k, v := range existing {
		if skipped[k] != nil {
			continue
		}
		merged[k] = v
	}
	for _, k := range reset {
		delete(merged, k)
	}
	for k, v := range set {
		merged[k] = v
	}

	// Keep sell.groups and sell.group_count mutually exclusive when only one is
	// patched by an agent (matching the settings UI's behavior).
	_, setGroups := set["sell.groups"]
	_, setCount := set["sell.group_count"]
	if setGroups && !setCount {
		var gs []string
		if json.Unmarshal(set["sell.groups"], &gs) == nil && len(gs) > 0 {
			merged["sell.group_count"] = json.RawMessage(`0`)
		}
	}
	if setCount && !setGroups {
		var cnt int
		if json.Unmarshal(set["sell.group_count"], &cnt) == nil && cnt > 0 {
			merged["sell.groups"] = json.RawMessage(`[]`)
		}
	}

	v, shared, err := s.saveSettingsLocked(ctx, merged, by, &curVer)
	newVer := s.settingsVer
	fanout := s.ApplySharedSettings
	s.settingsMu.Unlock()
	if err != nil {
		if errors.Is(err, store.ErrConflictRevision) {
			return v, err
		}
		return curVer, err
	}
	if fanout != nil {
		fanout(shared)
	}
	for k, err := range skipped {
		slog.Warn("dropping a setting saved on the dashboard; it no longer fits config.toml", "key", k, "err", err)
	}
	return newVer, nil
}

func (s *Server) saveSettingsLocked(ctx context.Context, all config.Settings, by int64, expectedVersion *int64) (int64, config.Settings, error) {
	if _, err := s.cfg.File().WithSettings(all); err != nil {
		return 0, nil, err
	}
	v, err := s.st.SaveSettingsIfVersion(ctx, all, by, expectedVersion)
	if err != nil {
		return v, nil, err
	}
	shared, err := s.applySettingsLocked(ctx)
	return v, shared, err
}

// ReloadSettings picks up settings another process saved, such as messwa
// dashboard while run is up. It does nothing when they haven't changed.
func (s *Server) ReloadSettings(ctx context.Context) error {
	if s.st == nil {
		return nil
	}
	s.settingsMu.Lock()
	v, err := s.st.SettingsVersion(ctx)
	if err != nil || v == s.settingsVer {
		s.settingsMu.Unlock()
		return err
	}
	shared, err := s.applySettingsLocked(ctx)
	fanout := s.ApplySharedSettings
	s.settingsMu.Unlock()
	if err == nil && fanout != nil {
		fanout(shared)
	}
	return err
}

// SharedSettings returns only the saved shared (admin-managed) settings from
// this server's store.
func (s *Server) SharedSettings(ctx context.Context) config.Settings {
	if s.st == nil {
		return nil
	}
	saved, _, err := s.st.Settings(ctx)
	if err != nil {
		return nil
	}
	shared := make(config.Settings)
	for k, v := range saved {
		if config.IsSharedSetting(k) {
			shared[k] = v
		}
	}
	return shared
}

func (s *Server) applySettingsLocked(ctx context.Context) (config.Settings, error) {
	saved, v, err := s.st.Settings(ctx)
	if err != nil {
		return nil, err
	}
	// Record the version even when it fails, so a bad save is reported once.
	s.settingsVer = v
	apply := config.Settings(saved)
	// Non-owner scoped accounts ignore any stray shared keys in their private
	// DB and overlay the root server's live shared settings underneath.
	if s.Root != nil && s.st != s.Root.st {
		merged := make(config.Settings, len(saved))
		for k, val := range s.Root.SharedSettings(ctx) {
			merged[k] = val
		}
		for k, val := range saved {
			if config.IsPerUserSetting(k) {
				merged[k] = val
			}
		}
		apply = merged
	}
	if _, err := s.cfg.Update(apply); err != nil {
		return nil, err
	}
	s.syncSellTools()
	shared := make(config.Settings)
	for k, val := range saved {
		if config.IsSharedSetting(k) {
			shared[k] = val
		}
	}
	return shared, nil
}

// ApplyRootShared merges shared settings from the root store into a non-owner
// account's live config without touching its private per-user overrides.
func (s *Server) ApplyRootShared(ctx context.Context, shared config.Settings) {
	if s.st == nil {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	saved, _, err := s.st.Settings(ctx)
	if err != nil {
		return
	}
	merged := make(config.Settings, len(shared)+len(saved))
	for k, v := range shared {
		if config.IsSharedSetting(k) {
			merged[k] = v
		}
	}
	for k, v := range saved {
		if config.IsPerUserSetting(k) {
			merged[k] = v
		}
	}
	if _, err := s.cfg.Update(merged); err != nil {
		slog.Warn("reapply account settings after shared update", "err", err)
	}
}

// syncSellTools adds or removes the live sell tools to match the live
// sell_tasks setting. Connected clients get a tools/list_changed notice.
func (s *Server) syncSellTools() {
	s.toolsMu.Lock()
	defer s.toolsMu.Unlock()
	if s.mcp == nil {
		return
	}
	switch on := s.sellEnabled(); {
	case on && !s.sellTools:
		s.addDynamicSellTools(s.mcp)
	case !on && s.sellTools:
		s.mcp.RemoveTools(s.dynamicSellToolNames()...)
	default:
		return
	}
	s.sellTools = !s.sellTools
}

// trackMCP remembers srv as the server syncSellTools changes.
func (s *Server) trackMCP(srv *mcp.Server, sellTools bool) {
	s.toolsMu.Lock()
	defer s.toolsMu.Unlock()
	s.mcp, s.sellTools = srv, sellTools
}

// GroupNames returns the name of each group messwa has seen, by JID.
func (s *Server) GroupNames(ctx context.Context) (map[string]string, error) {
	if s.st == nil {
		return map[string]string{}, nil
	}
	return s.st.GroupNames(ctx)
}
