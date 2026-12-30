package agent

import (
	"context"

	"github.com/xleotranx/wada-kit/kernel"
)

var (
	// ProfilesKey is an optional backend capability listing agent profiles.
	ProfilesKey = kernel.NewKey[Profiles]("agent.profiles")
	// WorkersKey is an optional backend capability listing supervised child workers.
	WorkersKey = kernel.NewKey[Workers]("agent.workers")
	// WorktreesKey is an optional backend capability reading a checkout's pull
	// request.
	WorktreesKey = kernel.NewKey[Worktrees]("agent.worktrees")

	// WorkerUpdated is emitted on the UI thread whenever a managed worker's status changes.
	WorkerUpdated = kernel.NewTopic[Worker]("agent.worker-updated")
)

type WorkerStatus uint8

const (
	WorkerIdle WorkerStatus = iota
	WorkerRunning
	WorkerWaitingApproval
	WorkerCompleted
	WorkerFailed
	WorkerStopped
)

// Worker represents a managed PiG child worker session.
type Worker struct {
	ID            SessionID
	ParentSession SessionID
	Name          string
	Directory     string
	Branch        string
	WorktreePath  string
	Mode          string
	Status        WorkerStatus
	LastError     string
	Updated       int64
}

// PRStatus summarizes a GitHub/Forge pull request associated with a worktree branch.
type PRStatus struct {
	Number         int
	Title          string
	State          string
	Draft          bool
	URL            string
	Checks         string
	ReviewDecision string
}

// Worktree describes one Git checkout or linked worktree.
type Worktree struct {
	RepoRoot   string
	Path       string
	Branch     string
	HeadCommit string
	IsMain     bool
	Dirty      bool
	PR         *PRStatus
}

// ProfileSource is where an agent profile is defined.
type ProfileSource uint8

const (
	ProfileUser    ProfileSource = iota // the user's, in the backend's data
	ProfileProject                      // the folder's wada.json
)

// Profile is a named way to start the embedded PiG agent: its model, effort,
// mode, and the instructions its first message begins with.
type Profile struct {
	Name         string
	Description  string
	Model        ModelRef
	Effort       string
	Mode         string
	Instructions string
	Source       ProfileSource
}

type Profiles interface {
	// Profiles is the profiles for an agent starting in directory, or the
	// user's only when it is empty.
	Profiles(ctx context.Context, directory string) ([]Profile, error)
	// SaveProfile creates or updates a user-scoped agent profile in agents.json.
	SaveProfile(ctx context.Context, profile Profile) error
	// DeleteProfile removes a user-scoped agent profile from agents.json.
	DeleteProfile(ctx context.Context, name string) error
}

type Workers interface {
	Workers(ctx context.Context, parent SessionID) ([]Worker, error)
}

type Worktrees interface {
	// PRStatus is the pull request of the branch checked out at directory,
	// or nil for none.
	PRStatus(ctx context.Context, directory string) (*PRStatus, error)
}
