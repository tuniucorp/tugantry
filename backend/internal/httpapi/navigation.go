package httpapi

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"tugantry/backend/internal/contextlock"
	"tugantry/backend/internal/observability"
	"tugantry/backend/internal/runtime"
	"tugantry/backend/internal/workspace"
)

func (s *Server) navigationSeedReady(owner string) bool {
	if _, migrates := s.agent.(workspace.NavigationMigrator); !migrates {
		return true
	}
	s.navMu.Lock()
	defer s.navMu.Unlock()
	return s.navReady[owner]
}

func (s *Server) navigation(ctx context.Context, owner string) (navigator workspace.Navigator, err error) {
	navigator, ok := s.agent.(workspace.Navigator)
	if !ok {
		return s.workspace, nil
	}
	// A policy read resolves existing authoritative navigation. A new Backend
	// need not migrate it again, and this route must never start migration.
	if runtime.IsAttachmentQuery(ctx) || s.navigationSeedReady(owner) {
		return navigator, nil
	}
	migrator := s.agent.(workspace.NavigationMigrator)
	s.navMu.Lock()
	if s.navLocks == nil {
		s.navLocks = make(map[string]*contextlock.Mutex)
	}
	if s.navLocks[owner] == nil {
		s.navLocks[owner] = &contextlock.Mutex{}
	}
	local := s.navLocks[owner]
	s.navMu.Unlock()
	budget := s.cfg.RequestTimeout
	if budget <= 0 {
		budget = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	key := fmt.Sprintf("%x", sha256.Sum256([]byte("backend/navigation/"+owner)))
	ctx, waited := observability.StartStage(ctx, "navigation_lock_wait", "layer", "backend", "kind", "local", "lock_key", key)
	err = local.LockContext(ctx)
	waited(err)
	if err != nil {
		return nil, err
	}
	defer local.Unlock()
	if s.navigationSeedReady(owner) {
		return navigator, nil
	}
	ctx, leased := observability.StartStage(ctx, "navigation_lock_wait", "layer", "backend", "kind", "database", "lock_key", key)
	holder, err := s.workspace.AcquireControlLease(ctx, "backend/navigation/"+owner, budget+time.Minute)
	leased(err)
	if err != nil {
		return nil, err
	}
	defer func() {
		cleanup, finish := runtime.CleanupContext(ctx)
		defer finish()
		_ = s.workspace.ReleaseControlLease(cleanup, "backend/navigation/"+owner, holder)
	}()
	ctx, migrated := observability.StartStage(ctx, "navigation_migration", "lock_key", key)
	defer func() { migrated(err) }()
	snapshot, err := s.workspace.ExportNavigation(ctx, owner)
	if err != nil {
		return nil, err
	}
	if err = migrator.MigrateNavigation(ctx, owner, snapshot); err != nil {
		if errors.Is(err, runtime.ErrPersonalModelUnsupported) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: migrate employee navigation", runtime.ErrRuntimeUnavailable)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	s.navMu.Lock()
	s.navReady[owner] = true
	s.navMu.Unlock()
	return navigator, nil
}
