package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
)

// Settings are the application-wide preferences.
type Settings struct {
	Theme      string `json:"theme"`      // system | dark | light | amoled
	Language   string `json:"language"`   // en | fa
	Accent     string `json:"accent"`     // blue | teal | purple | green
	ProxyHost  string `json:"proxyHost"`  // overrides the profile listen host
	ProxyPort  int    `json:"proxyPort"`  // 0 = use the profile value
	HTTPProxy  bool   `json:"httpProxy"`  // also expose an HTTP CONNECT proxy
	HTTPPort   int    `json:"httpPort"`
	AutoConnect string `json:"autoConnect"` // profile id to connect on launch
	StartMinimized bool  `json:"startMinimized"`
	MinimizeToTray bool  `json:"minimizeToTray"`
	AllowUDP       bool  `json:"allowUdp"`  // relay SOCKS5 UDP directly (not tunneled)
	// VerifyTunnel makes the engine ask the tunnel to carry a real connection
	// before the session is called connected. The tunnel library reports
	// success before any packet has travelled, so without this the interface
	// says "connected" while nothing works.
	VerifyTunnel   bool  `json:"verifyTunnel"`
	DebugLog       bool  `json:"debugLog"`
	KeepAwake      bool  `json:"keepAwake"`
	DefaultResolver string `json:"defaultResolver"`
	// ResolverPool is the shared set of DNS entry points, kept as
	// "host[:port[:auth]]" strings. Scanning and profiles both draw from it, so a
	// user who has found working resolvers once does not have to paste them into
	// every profile.
	ResolverPool []string `json:"resolverPool"`
	WindowSize     [2]int   `json:"windowSize"`
}

// DefaultSettings mirrors the Android PreferencesDataStore defaults.
func DefaultSettings() Settings {
	return Settings{
		Theme:      "system",
		Language:   "en",
		Accent:     "blue",
		ProxyHost:  "127.0.0.1",
		HTTPProxy:  true,
		HTTPPort:   0,
		// Off by default: closing the window has to close the program. Hiding to
		// a tray the user cannot see reads as a process stuck in the background.
		MinimizeToTray: false,
		DebugLog:   false,
		VerifyTunnel: true,
		WindowSize: [2]int{1120, 780},
	}
}

// database is the on-disk document. Keeping it a single JSON file makes the
// state trivial to back up, diff and move between machines.
type database struct {
	Version   int        `json:"version"`
	Profiles  []*Profile `json:"profiles"`
	Settings  Settings    `json:"settings"`
	ActiveID  string     `json:"activeProfileId"`
	NextOrder int        `json:"nextOrder"`
}

// Store is a concurrency-safe profile and settings repository backed by one
// JSON file under the user's configuration directory.
type Store struct {
	mu   sync.Mutex
	path string
	db   database
	dirty bool
}

// ErrNotFound is returned when a profile id is unknown.
var ErrNotFound = errors.New("profile not found")

// OpenStore loads (or creates) the store file. If dir is empty the platform
// configuration directory is used.
func OpenStore(dir string) (*Store, error) {
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			base = "."
		}
		dir = filepath.Join(base, "SlipNet")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create config dir: %w", err)
	}
	s := &Store{path: filepath.Join(dir, "slipnet-desktop.json")}
	s.db = database{Version: 1, Settings: DefaultSettings(), NextOrder: 1}

	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.dirty = true
		return s, s.flushLocked()
	}
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var disk database
	if err := json.Unmarshal(raw, &disk); err != nil {
		return nil, fmt.Errorf("parse %s: %w (fix or remove the file)", s.path, err)
	}
	// DeepEqual rather than ==: Settings now carries the resolver pool, and a
	// struct containing a slice is not comparable — that broke the build in every
	// package that imports model. The test itself is still "did this file have no
	// settings block at all", which per-field repair would not express: ProxyPort
	// of 0 is a meaningful value (use the profile's port), not a missing one.
	if reflect.DeepEqual(disk.Settings, Settings{}) {
		disk.Settings = DefaultSettings()
	}
	// A settings file written before the tunnel check existed has no
	// "verifyTunnel" key, and a missing key unmarshals to false - which would
	// silently turn the check off for everyone who already had a
	// configuration. So the key is looked for in the file itself.
	if !settingsHasKey(raw, "verifyTunnel") {
		disk.Settings.VerifyTunnel = true
	}
	if disk.NextOrder == 0 {
		disk.NextOrder = 1
	}
	for _, p := range disk.Profiles {
		normalize(p)
	}
	disk.Profiles = dedupe(disk.Profiles)
	s.db = disk
	return s, nil
}

// settingsHasKey reports whether the settings block of a stored document
// carries the named key. It is how a setting added in a later version is told
// apart from one the user has explicitly turned off.
func settingsHasKey(raw []byte, key string) bool {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false
	}
	settings, ok := doc["settings"]
	if !ok {
		return false
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(settings, &fields); err != nil {
		return false
	}
	_, ok = fields[key]
	return ok
}

// normalize fills defaults for records written by older builds.
func normalize(p *Profile) {
	def := NewProfile(p.Tunnel)
	if p.KeepAliveInterval == 0 {
		p.KeepAliveInterval = def.KeepAliveInterval
	}
	if p.ListenPort == 0 {
		p.ListenPort = def.ListenPort
	}
	if p.ListenHost == "" {
		p.ListenHost = def.ListenHost
	}
	if p.SSHPort == 0 {
		p.SSHPort = def.SSHPort
	}
	if p.SSHHost == "" {
		p.SSHHost = def.SSHHost
	}
	if p.SSHAuthType == "" {
		p.SSHAuthType = def.SSHAuthType
	}
	if p.DNSTransport == "" {
		p.DNSTransport = def.DNSTransport
	}
	if p.CongestionControl == "" {
		p.CongestionControl = def.CongestionControl
	}
	if p.ResolverMode == "" {
		p.ResolverMode = def.ResolverMode
	}
	if p.RRSpreadCount == 0 {
		p.RRSpreadCount = def.RRSpreadCount
	}
	if p.VayRecordType == "" {
		p.VayRecordType = def.VayRecordType
	}
	if p.VayMaxQnameLen == 0 {
		p.VayMaxQnameLen = def.VayMaxQnameLen
	}
	if p.SOCKSServerPort == 0 {
		p.SOCKSServerPort = def.SOCKSServerPort
	}
	if p.NaivePort == 0 {
		p.NaivePort = def.NaivePort
	}
	if p.CdnPort == 0 {
		p.CdnPort = def.CdnPort
	}
	if p.SSHWsPath == "" {
		p.SSHWsPath = def.SSHWsPath
	}
	if p.VlessSecurity == "" {
		p.VlessSecurity = def.VlessSecurity
	}
	if p.VlessTransport == "" {
		p.VlessTransport = def.VlessTransport
	}
	if p.VlessWsPath == "" {
		p.VlessWsPath = def.VlessWsPath
	}
	if p.SniFragmentStrategy == "" {
		p.SniFragmentStrategy = def.SniFragmentStrategy
	}
	if p.SniFragmentDelayMs == 0 {
		p.SniFragmentDelayMs = def.SniFragmentDelayMs
	}
	if p.SniSpoofTtl == 0 {
		p.SniSpoofTtl = def.SniSpoofTtl
	}
	if p.SoarTcpMode == "" {
		p.SoarTcpMode = def.SoarTcpMode
	}
	if p.SoarDiscoveryList == "" {
		p.SoarDiscoveryList = def.SoarDiscoveryList
	}
	if p.ID == "" {
		p.ID = newID()
	}
	if p.CreatedAt == 0 {
		p.CreatedAt = nowMillis()
	}
	if p.Tunnel == "" {
		p.Tunnel = TunnelDNSTT
	}
}

func dedupe(ps []*Profile) []*Profile {
	seen := map[string]bool{}
	out := ps[:0]
	for _, p := range ps {
		key := p.ID
		if seen[key] {
			key = p.ID + "-" + newID()
			p.ID = key
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// Path is the file the store persists to.
func (s *Store) Path() string { return s.path }

// Settings returns a copy of the preferences.
func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Settings
}

// SetSettings replaces the preferences and saves.
func (s *Store) SetSettings(v Settings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.Settings = v
	s.markDirty()
}

// Profiles returns the ordered profile list.
func (s *Store) Profiles() []*Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]*Profile(nil), s.db.Profiles...)
	SortProfiles(out)
	return out
}

// Profile looks one profile up by id.
func (s *Store) Profile(id string) (*Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.db.Profiles {
		if p.ID == id {
			return p, nil
		}
	}
	return nil, ErrNotFound
}

// ProfileByName looks a profile up by its display name.
func (s *Store) ProfileByName(name string) (*Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.db.Profiles {
		if p.Name == name {
			return p, nil
		}
	}
	return nil, ErrNotFound
}

// SaveProfile inserts or updates a profile and persists.
func (s *Store) SaveProfile(p *Profile) error {
	if p == nil {
		return errors.New("nil profile")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	normalize(p)
	if p.SortOrder == 0 {
		p.SortOrder = s.db.NextOrder
		s.db.NextOrder++
	}
	p.UpdatedAt = nowMillis()
	for i, cur := range s.db.Profiles {
		if cur.ID == p.ID {
			s.db.Profiles[i] = p
			s.markDirty()
			return nil
		}
	}
	s.db.Profiles = append(s.db.Profiles, p)
	s.markDirty()
	return nil
}

// DeleteProfile removes a profile.
func (s *Store) DeleteProfile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.db.Profiles[:0]
	found := false
	for _, p := range s.db.Profiles {
		if p.ID == id {
			found = true
			continue
		}
		out = append(out, p)
	}
	if !found {
		return ErrNotFound
	}
	s.db.Profiles = out
	if s.db.ActiveID == id {
		s.db.ActiveID = ""
	}
	s.markDirty()
	return nil
}

// ActiveID is the profile selected in the UI.
func (s *Store) ActiveID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.ActiveID
}

// SetActive marks the selected profile.
func (s *Store) SetActive(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.ActiveID = id
	for _, p := range s.db.Profiles {
		p.IsActive = p.ID == id
	}
	s.markDirty()
}

// ActiveProfile returns the selected profile, if it still exists.
func (s *Store) ActiveProfile() *Profile {
	id := s.ActiveID()
	p, err := s.Profile(id)
	if err != nil {
		return nil
	}
	return p
}

// SetOrder rewrites the sort order from the given id sequence (list drags).
func (s *Store) SetOrder(ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rank := make(map[string]int, len(ids))
	for i, id := range ids {
		rank[id] = i + 1
	}
	for _, p := range s.db.Profiles {
		if v, ok := rank[p.ID]; ok {
			p.SortOrder = v
		}
	}
	sort.Sort(byOrder(s.db.Profiles))
	s.markDirty()
}

type byOrder []*Profile

func (b byOrder) Len() int           { return len(b) }
func (b byOrder) Swap(i, j int)      { b[i], b[j] = b[j], b[i] }
func (b byOrder) Less(i, j int) bool { return b[i].SortOrder < b[j].SortOrder }

// ImportURI adds a config from a slipnet:// or vless:// string. Multiple
// configs may be separated by newlines, matching the app's bundle export.
func (s *Store) ImportURI(text string) ([]*Profile, error) {
	var added []*Profile
	var errs []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		p, err := ParseURI(line)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", first(line, 24), err))
			continue
		}
		if dup := s.findBySignature(p); dup != nil {
			errs = append(errs, fmt.Sprintf("%q already exists", dup.Name))
			continue
		}
		if err := s.SaveProfile(p); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		added = append(added, p)
	}
	if len(added) == 0 && len(errs) > 0 {
		return nil, errors.New(strings.Join(errs, "; "))
	}
	if len(errs) > 0 {
		return added, fmt.Errorf("imported %d, skipped: %s", len(added), strings.Join(errs, "; "))
	}
	return added, nil
}

func (s *Store) findBySignature(p *Profile) *Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	sig := signature(p)
	for _, q := range s.db.Profiles {
		if signature(q) == sig {
			return q
		}
	}
	return nil
}

func signature(p *Profile) string {
	return strings.Join([]string{p.Tunnel, p.Domain, p.DNSTTPublicKey, p.SSHUser, p.ListenHost}, "\x00")
}

// ExportURIs renders every profile back to its config string.
func (s *Store) ExportURIs() string {
	var b strings.Builder
	for _, p := range s.Profiles() {
		b.WriteString(URI(p))
		b.WriteByte('\n')
	}
	return b.String()
}

// Flush writes the store if anything changed since the last save.
func (s *Store) Flush() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flushLocked()
}

func (s *Store) markDirty() {
	s.dirty = true
	// Saving is cheap (a few KB) and the app can be killed without warning,
	// so persist immediately instead of relying on a shutdown hook.
	_ = s.flushLocked()
}

func (s *Store) flushLocked() error {
	if !s.dirty {
		return nil
	}
	raw, err := json.MarshalIndent(s.db, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		// Windows: a rename over an existing file can fail on the first try.
		time.Sleep(20 * time.Millisecond)
		if err2 := os.Rename(tmp, s.path); err2 != nil {
			return err
		}
	}
	s.dirty = false
	return nil
}
