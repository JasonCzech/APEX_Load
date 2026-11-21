package storage

import (
	"errors"
	"strings"
)

// AllProjects is the project argument that asks a project-filtered list
// function for rows from every project. Boot loaders, schedulers and
// global-scope API reads pass it explicitly.
//
// An empty project id is not a synonym for it. Elsewhere in this package an
// empty project id means the default project (normalizeProjectID), so the list
// functions that accept AllProjects reject an empty id with
// ErrProjectScopeRequired instead of guessing which of the two was meant.
const AllProjects = "*"

// ErrProjectScopeRequired is returned by a project-filtered list function
// called with an empty project id.
var ErrProjectScopeRequired = errors.New("project id is required; pass storage.AllProjects to list every project")

// ErrAllProjectsNotAProjectID is returned by a write that is given
// AllProjects as the project of the row it stores. A row stored under the
// sentinel would read back as "every project" through the list functions.
var ErrAllProjectsNotAProjectID = errors.New("project id \"*\" is reserved for listing every project and cannot be stored")

// IsAllProjects reports whether projectID is the AllProjects sentinel.
func IsAllProjects(projectID string) bool {
	return strings.TrimSpace(projectID) == AllProjects
}

// rejectAllProjectsProjectID guards writes to tables whose project_id has no
// foreign key to projects (or no owned-project lock), so the sentinel can
// never be stored as a project.
func rejectAllProjectsProjectID(projectID string) error {
	if IsAllProjects(projectID) {
		return ErrAllProjectsNotAProjectID
	}
	return nil
}

// resolveListProjectScope splits a list function's project argument into the
// project to filter on, or all=true for AllProjects. A non-empty id is returned
// unchanged so each caller keeps its existing normalization.
func resolveListProjectScope(projectID string) (filter string, all bool, err error) {
	switch strings.TrimSpace(projectID) {
	case "":
		return "", false, ErrProjectScopeRequired
	case AllProjects:
		return "", true, nil
	}
	return projectID, false, nil
}
