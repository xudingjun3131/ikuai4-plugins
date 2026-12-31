package capture

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// PauseStore 持久化「只代理 / 记录」开关。paused=true 时规则与脚本改写照常
// 执行，但不记录新增会话；引擎重启后仍保持用户上次选择。
type PauseStore struct {
	path   string
	paused bool
}

type pauseFile struct {
	Paused bool `json:"paused"`
}

// NewPauseStore loads capture_paused.json. Missing file defaults to paused
// (proxy-only), because flow retention is an analysis-time opt-in.
func NewPauseStore(dataDir string) (*PauseStore, error) {
	p := &PauseStore{path: filepath.Join(dataDir, "capture_paused.json"), paused: true}
	b, err := os.ReadFile(p.path)
	if os.IsNotExist(err) {
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	var v pauseFile
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, fmt.Errorf("capture_paused.json: %w", err)
	}
	p.paused = v.Paused
	return p, nil
}

func (p *PauseStore) Paused() bool { return p.paused }

func (p *PauseStore) Set(paused bool) error {
	b, err := json.Marshal(pauseFile{Paused: paused})
	if err != nil {
		return err
	}
	dir := filepath.Dir(p.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := p.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, p.path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	p.paused = paused
	return nil
}
