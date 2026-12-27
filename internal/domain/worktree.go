package domain

// WorktreeState describes the state of the working tree at scan time.
type WorktreeState string

const (
	// WorktreeClean means the working tree has no tracked or untracked changes.
	WorktreeClean WorktreeState = "clean"
	// WorktreeDirty means the working tree has tracked or untracked changes.
	WorktreeDirty WorktreeState = "dirty"
	// WorktreeUnknown means the state could not be determined.
	WorktreeUnknown WorktreeState = "unknown"
)

// WorktreeStatus reports the working tree state and, when dirty, the list of
// changed or untracked paths relative to the scan root.
type WorktreeStatus struct {
	State WorktreeState
	Files []string
}

// NormalizeWorktreeStatus validates a WorktreeStatus so renderers always see a
// canonical value. An empty or unknown state becomes WorktreeUnknown. Files are
// kept sorted and de-duplicated only when the state is WorktreeDirty; every
// other state returns a non-nil empty slice. The input is never mutated.
func NormalizeWorktreeStatus(s WorktreeStatus) WorktreeStatus {
	switch s.State {
	case WorktreeClean, WorktreeDirty, WorktreeUnknown:
	default:
		return WorktreeStatus{State: WorktreeUnknown, Files: []string{}}
	}
	if s.State != WorktreeDirty {
		return WorktreeStatus{State: s.State, Files: []string{}}
	}
	return WorktreeStatus{State: WorktreeDirty, Files: sortedUnique(s.Files)}
}
