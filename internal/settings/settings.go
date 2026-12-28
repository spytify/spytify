package settings

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
)

// Store is the live settings: defaults, then config.toml, then in-memory
// overrides.
type Store struct {
	mu        sync.RWMutex
	path      string
	values    map[string]any
	overrides map[string]any
	warnings  []string
}

// Open loads path, creating nothing until the first Set. Invalid or unknown
// entries in the file are reported by Warnings and replaced by defaults.
func Open(path string) (*Store, error) {
	s := &Store{
		path:      path,
		values:    defaults(),
		overrides: map[string]any{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	s.keepFormerOutputDir()
	return s, nil
}

// formerOutputDir was the default output folder up to 2.0.0-alpha.7. On
// Windows, the Music folder is often synced by OneDrive, or kept from
// unknown apps by Controlled folder access.
const formerOutputDir = "~/Music/Spytify"

// keepFormerOutputDir leaves an install that recorded in the former
// default folder there, until the new one is made: a default changed
// under it would hide its tracks from the Library.
func (s *Store) keepFormerOutputDir() {
	d, _ := Lookup(OutputDir.name)
	def, _ := d.Default.(string)
	if s.values[OutputDir.name] != def || !isDir(ExpandHome(formerOutputDir)) || isDir(ExpandHome(def)) {
		return
	}
	s.values[OutputDir.name] = formerOutputDir
}

// IsDefaultOutputDir says dir is the default output folder or the former
// one, which name no one past the home folder.
func IsDefaultOutputDir(dir string) bool {
	if dir == "" {
		return false
	}
	d, _ := Lookup(OutputDir.name)
	def, _ := d.Default.(string)
	dir = filepath.Clean(ExpandHome(dir))
	return dir == filepath.Clean(ExpandHome(def)) || dir == filepath.Clean(ExpandHome(formerOutputDir))
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}

func defaults() map[string]any {
	m := make(map[string]any, len(Table))
	for _, d := range Table {
		m[d.Key] = d.Default
	}
	return m
}

func (s *Store) load() error {
	raw := map[string]any{}
	if _, err := toml.DecodeFile(s.path, &raw); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %s: %w", s.path, err)
	}
	flat := map[string]any{}
	flatten("", raw, flat)
	keys := make([]string, 0, len(flat))
	for k := range flat {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	full := false
	for _, k := range keys {
		key := k
		if to, ok := renamed[k]; ok {
			if _, both := flat[to]; to == "" || both {
				continue
			}
			key = to
		}
		d, ok := Lookup(key)
		if !ok {
			s.warnings = append(s.warnings, fmt.Sprintf("%s: unknown key ignored", k))
			continue
		}
		v, err := d.Coerce(flat[k])
		if err != nil {
			s.warnings = append(s.warnings, fmt.Sprintf("%s: %v, default kept", k, err))
			continue
		}
		s.values[key] = v
		full = full || v == d.Default
	}
	// Up to 2.0.0-alpha.4, config.toml held every setting, defaults too, so
	// its normalize = true was the default of the time, not a choice. A file
	// saved since holds no default, which tells the two apart.
	if full && s.values[RecorderNormalize.name] == true {
		s.values[RecorderNormalize.name] = false
	}
	// The former default output folder, written there the same way, is
	// kept only where it holds recordings (keepFormerOutputDir).
	if d, _ := Lookup(OutputDir.name); full && s.values[OutputDir.name] == formerOutputDir {
		s.values[OutputDir.name] = d.Default
	}
	return nil
}

// renamed are keys of earlier versions found in a config file: the value
// goes to the new key, unless the file has it too, or is dropped without a
// warning when the setting is gone.
var renamed = map[string]string{
	"output.counter_start":    OutputCounterNext.name,
	"tags.track_from_counter": "",
	// Whole tracks of any length are kept and incomplete ones never are,
	// so a minimum length has nothing left to do.
	"recorder.min_seconds": "",
	// A pause ends the take (#1087): no pause is cut out of one, so no
	// fade around it is measured.
	"recorder.pause_fade_db": "",
	// Podcasts were never taken for ads; skip_short_untitled at 0 records
	// short untitled items.
	"recorder.record_everything": "",
}

func flatten(prefix string, in map[string]any, out map[string]any) {
	for k, v := range in {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if m, ok := v.(map[string]any); ok {
			// "artist/album" style keys never nest; only real tables recurse.
			flatten(key, m, out)
			continue
		}
		out[key] = v
	}
}

// Path is the config file location.
func (s *Store) Path() string { return s.path }

// Warnings lists problems found while loading config.toml.
func (s *Store) Warnings() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.warnings...)
}

// Get returns the requested keys, or every key when keys is empty. Unknown
// keys are listed separately.
func (s *Store) Get(keys []string) (values map[string]any, unknown []string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(keys) == 0 {
		for _, d := range Table {
			keys = append(keys, d.Key)
		}
	}
	values = make(map[string]any, len(keys))
	for _, k := range keys {
		d, ok := Lookup(k)
		if !ok {
			unknown = append(unknown, k)
			continue
		}
		values[k] = s.publicLocked(d)
	}
	return values, unknown
}

func (s *Store) publicLocked(d *Def) any {
	if v, ok := s.overrides[d.Key]; ok {
		return v
	}
	return s.values[d.Key]
}

// Set validates and persists values. Unknown keys and invalid values are
// rejected individually; the valid ones are applied. The returned map is what
// changed, ready for a settings.changed event.
func (s *Store) Set(in map[string]any) (applied []string, rejected map[string]string, changed map[string]any, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rejected = map[string]string{}
	changed = map[string]any{}
	next := make(map[string]any, len(s.values))
	for k, v := range s.values {
		next[k] = v
	}
	for _, k := range sortedKeys(in) {
		d, ok := Lookup(k)
		if !ok {
			rejected[k] = "unknown setting"
			continue
		}
		v, cerr := d.Coerce(in[k])
		if cerr != nil {
			rejected[k] = cerr.Error()
			continue
		}
		next[k] = v
		applied = append(applied, k)
	}
	if len(applied) > 0 {
		if err := save(s.path, next); err != nil {
			return nil, rejected, nil, err
		}
		s.values = next
		for _, k := range applied {
			delete(s.overrides, k)
			changed[k] = s.values[k]
		}
	}
	sort.Strings(applied)
	return applied, rejected, changed, nil
}

// Override applies values for this process only, without writing
// config.toml. spytifyd --once --set uses it.
func (s *Store) Override(in map[string]any) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	rejected := map[string]string{}
	for k, raw := range in {
		d, ok := Lookup(k)
		if !ok {
			rejected[k] = "unknown setting"
			continue
		}
		v, err := d.Coerce(raw)
		if err != nil {
			rejected[k] = err.Error()
			continue
		}
		s.overrides[k] = v
	}
	return rejected
}

// Reset puts every key under prefix back to its default ("" resets all).
func (s *Store) Reset(prefix string) (changed map[string]any, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]any, len(s.values))
	for k, v := range s.values {
		next[k] = v
	}
	changed = map[string]any{}
	for _, d := range Table {
		if prefix != "" && d.Key != prefix && !strings.HasPrefix(d.Key, prefix+".") {
			continue
		}
		if next[d.Key] != d.Default {
			changed[d.Key] = d.Default
		}
		next[d.Key] = d.Default
		delete(s.overrides, d.Key)
	}
	if err := save(s.path, next); err != nil {
		return nil, err
	}
	s.values = next
	return changed, nil
}

// Values returns an immutable snapshot for the core to read from.
func (s *Store) Values() Values {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m := make(map[string]any, len(s.values))
	for k, v := range s.values {
		m[k] = v
	}
	for k, v := range s.overrides {
		m[k] = v
	}
	return Values{m: m}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func save(path string, values map[string]any) error {
	nested := map[string]any{}
	for _, d := range Table {
		v, ok := values[d.Key]
		// A setting at its default is left out, so that a default changed in
		// a later version reaches it.
		if !ok || v == d.Default {
			continue
		}
		parts := strings.Split(d.Key, ".")
		node := nested
		for _, p := range parts[:len(parts)-1] {
			child, ok := node[p].(map[string]any)
			if !ok {
				child = map[string]any{}
				node[p] = child
			}
			node = child
		}
		node[parts[len(parts)-1]] = v
	}
	var buf bytes.Buffer
	buf.WriteString("# spytify settings. Edit through spytify-cli set key=value or the UI;\n")
	buf.WriteString("# the daemon validates every value. A setting at its default is left out.\n\n")
	if err := toml.NewEncoder(&buf).Encode(nested); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Values is a read-only snapshot of every setting.
type Values struct {
	m map[string]any
}

func (v Values) mustDef(key Key) *Def {
	d, ok := Lookup(key.name)
	if !ok {
		panic("settings: unknown key " + key.name)
	}
	return d
}

func (v Values) raw(key Key) any {
	d := v.mustDef(key)
	if x, ok := v.m[key.name]; ok {
		return x
	}
	return d.Default
}

func (v Values) String(key Key) string {
	s, _ := v.raw(key).(string)
	return s
}

func (v Values) Bool(key Key) bool {
	b, _ := v.raw(key).(bool)
	return b
}

func (v Values) Int(key Key) int64 {
	n, _ := v.raw(key).(int64)
	return n
}

func (v Values) Float(key Key) float64 {
	f, _ := v.raw(key).(float64)
	return f
}

func (v Values) Duration(key Key) time.Duration {
	d, _ := time.ParseDuration(v.String(key))
	return d
}

// Path expands a leading ~ to the home directory.
func (v Values) Path(key Key) string {
	return ExpandHome(v.String(key))
}

// With returns a copy with one key replaced, for tests.
func (v Values) With(key Key, value any) Values {
	d := v.mustDef(key)
	cv, err := d.Coerce(value)
	if err != nil {
		panic(fmt.Sprintf("settings: %s: %v", key, err))
	}
	m := make(map[string]any, len(v.m)+1)
	for k, x := range v.m {
		m[k] = x
	}
	m[key.name] = cv
	return Values{m: m}
}

// Defaults is a snapshot of the default values, for tests and --once runs.
func Defaults() Values {
	return Values{m: defaults()}
}
