package domain

import "sync/atomic"

const (
	SnapshotProgressModeIdle    = "idle"
	SnapshotProgressModeBackup  = "backup"
	SnapshotProgressModeRestore = "restore"
)

// SnapshotProgress tracks the state of a data pull/push operation.
type SnapshotProgress struct {
	Percentage atomic.Int64
	Mode       atomic.Value // stores string
}

func NewSnapshotProgress() *SnapshotProgress {
	sp := &SnapshotProgress{}
	sp.Mode.Store(SnapshotProgressModeIdle)
	return sp
}

type AnnotationInfo struct {
	MinRam  string
	MinDisk string
	MinCpu  string
	Image   string
	Smart   bool
	Ports   map[string]string
}
