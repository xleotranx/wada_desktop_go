package orchestrator

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"wada-desktop-go/internal/protocol"
)

const persistedWorkersFile = "workers.json"

type persistedWorker struct {
	Info     protocol.WorkerInfo `json:"info"`
	Messages []protocol.Message  `json:"messages,omitempty"`
}

func (o *Orchestrator) rehydrateExternalWorkers() {
	if o.dataDir == "" {
		return
	}
	path := filepath.Join(o.dataDir, persistedWorkersFile)
	data, err := os.ReadFile(path)
	if err != nil || errors.Is(err, fs.ErrNotExist) {
		return
	}
	var list []persistedWorker
	if err := json.Unmarshal(data, &list); err != nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, pw := range list {
		if pw.Info.ID == "" || pw.Info.Provider == "pig" {
			continue
		}
		if _, exists := o.workers[pw.Info.ID]; exists {
			continue
		}
		info := pw.Info
		if info.Status == protocol.WorkerRunning || info.Status == protocol.WorkerWaitingApproval || info.Status == protocol.WorkerIdle {
			info.Status = protocol.WorkerStopped
		}
		o.workers[info.ID] = &managedWorker{
			info:    info,
			msgs:    slices.Clone(pw.Messages),
			stopped: true,
		}
	}
}

func (o *Orchestrator) persistExternalWorkers() {
	if o.dataDir == "" {
		return
	}
	o.mu.Lock()
	workers := make([]*managedWorker, 0, len(o.workers))
	for _, w := range o.workers {
		if !w.isPiG {
			workers = append(workers, w)
		}
	}
	o.mu.Unlock()

	list := make([]persistedWorker, 0, len(workers))
	for _, w := range workers {
		w.mu.Lock()
		list = append(list, persistedWorker{
			Info:     w.info,
			Messages: slices.Clone(w.msgs),
		})
		w.mu.Unlock()
	}

	path := filepath.Join(o.dataDir, persistedWorkersFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	data, err := json.Marshal(list)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".workers-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	_ = os.Rename(tmpName, path)
}
