package errand

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/team/store"
)

// Directory resolves the projects and teams an errand may be assigned to.
// Assignment is checked here rather than in the store so the store stays
// usable in tests without a team catalog.
type Directory struct {
	Teams *store.Store
	// GitCheck reports whether dir is inside a git work tree. Nil uses git.
	GitCheck func(ctx context.Context, dir string) error
}

// Project resolves a project by id or exact name.
func (d *Directory) Project(ctx context.Context, ref string) (*store.Project, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, fmt.Errorf("%w: project is required", ErrInvalid)
	}
	if d == nil || d.Teams == nil {
		return nil, errors.New("project catalog is not available")
	}
	p, err := d.Teams.GetProject(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("%w: unknown project %q", ErrInvalid, ref)
	}
	return p, nil
}

// Team returns the canonical name of a team that has a leader, matched case
// insensitively. Only such teams can run L2 sessions.
func (d *Directory) Team(ctx context.Context, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("%w: team is required", ErrInvalid)
	}
	teams, err := d.TeamNames(ctx)
	if err != nil {
		return "", err
	}
	for _, t := range teams {
		if strings.EqualFold(t, name) {
			return t, nil
		}
	}
	return "", fmt.Errorf("%w: unknown team %q (available: %s)", ErrInvalid, name, strings.Join(teams, ", "))
}

// TeamNames lists the teams that have a leader.
func (d *Directory) TeamNames(ctx context.Context) ([]string, error) {
	if d == nil || d.Teams == nil {
		return nil, errors.New("team catalog is not available")
	}
	teams, err := d.Teams.ListTeams(ctx)
	if err != nil {
		return nil, err
	}
	leaders, err := d.Teams.ListLeaders(ctx)
	if err != nil {
		return nil, err
	}
	hasLeader := make(map[string]bool, len(leaders))
	for _, a := range leaders {
		hasLeader[strings.ToLower(a.TeamName)] = true
	}
	names := []string{}
	for _, t := range teams {
		if hasLeader[strings.ToLower(t.Name)] {
			names = append(names, t.Name)
		}
	}
	return names, nil
}

// Catalog lists the projects and the teams with a leader, for the
// Dispatcher's prompt.
func (d *Directory) Catalog(ctx context.Context) (Catalog, error) {
	var c Catalog
	if d == nil || d.Teams == nil {
		return c, errors.New("project catalog is not available")
	}
	projects, err := d.Teams.ListProjects(ctx)
	if err != nil {
		return c, err
	}
	for _, p := range projects {
		c.Projects = append(c.Projects, CatalogEntry{ID: p.ID, Name: p.Name, Path: p.Path, Description: p.Description})
	}
	names, err := d.TeamNames(ctx)
	if err != nil {
		return c, err
	}
	teams, _ := d.Teams.ListTeams(ctx)
	for _, name := range names {
		entry := CatalogEntry{Name: name}
		for _, t := range teams {
			if strings.EqualFold(t.Name, name) {
				entry.Description = t.Description
			}
		}
		c.Teams = append(c.Teams, entry)
	}
	return c, nil
}

// CheckProject is the store's ProjectChecker: the project must exist and its
// directory must be inside a git work tree, because every errand runs in its
// own worktree. An empty directory also passes; the Runner initializes it
// when the first errand starts (bootstrapRepo).
func (d *Directory) CheckProject(ctx context.Context, projectID string) error {
	p, err := d.Project(ctx, projectID)
	if err != nil {
		return err
	}
	check := d.GitCheck
	if check == nil {
		check = gitWorkTree
	}
	if err := check(ctx, p.Path); err != nil {
		return fmt.Errorf("project %q is not a git repository and is not empty (%s)", p.Name, p.Path)
	}
	return nil
}

func gitWorkTree(ctx context.Context, dir string) error {
	if empty, err := isEmptyDir(dir); err == nil && empty {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--is-inside-work-tree").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(out)) != "true" {
		return errors.New("not inside a work tree")
	}
	return nil
}
