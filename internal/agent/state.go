package agent

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"litehost/internal/protocol"
)

type stateRecord struct {
	Spec          protocol.BotSpec `json:"spec"`
	InstallFailed bool             `json:"installFailed,omitempty"`
}

// StateStore persists the bots the agent manages (state.json).
type StateStore struct {
	path string
	mu   sync.Mutex
	m    map[string]stateRecord
}

// LoadState reads path; a missing file yields an empty store.
func LoadState(path string) (*StateStore, error) {
	s := &StateStore{path: path, m: map[string]stateRecord{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.m); err != nil {
		return nil, err
	}
	if s.m == nil {
		s.m = map[string]stateRecord{}
	}
	return s, nil
}

func (s *StateStore) saveLocked() error {
	b, err := json.Marshal(s.m)
	if err != nil {
		return err
	}
	return writeAtomic(s.path, b, 0o600, 0o755)
}

func (s *StateStore) Get(id string) (protocol.BotSpec, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[id]
	return r.Spec, ok
}

// InstallFailed reports the persisted install-failed flag.
func (s *StateStore) InstallFailed(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[id].InstallFailed
}

// Put stores spec, keeping the InstallFailed flag of an existing record.
func (s *StateStore) Put(spec protocol.BotSpec) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, had := s.m[spec.ID]
	s.m[spec.ID] = stateRecord{Spec: spec, InstallFailed: old.InstallFailed}
	if err := s.saveLocked(); err != nil {
		if had {
			s.m[spec.ID] = old
		} else {
			delete(s.m, spec.ID)
		}
		return err
	}
	return nil
}

func (s *StateStore) SetInstallFailed(id string, v bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.m[id]
	if !ok {
		return errors.New("bot não encontrado")
	}
	if r.InstallFailed == v {
		return nil
	}
	r.InstallFailed = v
	s.m[id] = r
	return s.saveLocked()
}

func (s *StateStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.m[id]
	if !ok {
		return nil
	}
	delete(s.m, id)
	if err := s.saveLocked(); err != nil {
		s.m[id] = old
		return err
	}
	return nil
}

// All returns every spec sorted by id.
func (s *StateStore) All() []protocol.BotSpec {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.BotSpec, 0, len(s.m))
	for _, r := range s.m {
		out = append(out, r.Spec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// writeAtomic writes data to path via a temp file in the same dir + rename.
func writeAtomic(path string, data []byte, mode, dirMode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(mode); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
