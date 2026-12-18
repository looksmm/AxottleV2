package coredata

import "context"

// WorkspaceRuntime is implemented by the same service that performs the
// operations. An API plane without one cannot offer provisioning or backups.
type WorkspaceRuntime interface {
	ArchivesReady(context.Context, string, bool, bool) (ArchiveAccess, error)
	FleetReady() bool
}

type ArchiveAccess struct {
	Global       bool
	CreateIssue  string
	RestoreIssue string
}

func (a ArchiveAccess) CanCreate() bool  { return a.Global && a.CreateIssue == "" }
func (a ArchiveAccess) CanRestore() bool { return a.Global && a.RestoreIssue == "" }
