package main

import (
	"errors"
	"fmt"

	"github.com/Triagearr/Triagearr/internal/actor"
	"github.com/Triagearr/Triagearr/internal/clients/arr/registry"
	"github.com/Triagearr/Triagearr/internal/clients/torrent/qbit"
	"github.com/Triagearr/Triagearr/internal/clients/torrent/torrentregistry"
	"github.com/Triagearr/Triagearr/internal/config"
	"github.com/Triagearr/Triagearr/internal/scorer"
	"github.com/Triagearr/Triagearr/internal/store"
	"github.com/Triagearr/Triagearr/internal/triagearr"
)

// registryDeleter adapts the registry's typed accessor into the
// actor.DeleterResolver function shape.
func registryDeleter(reg *registry.Registry) actor.DeleterResolver {
	return func(name string) (triagearr.FileDeleter, bool) {
		return reg.Deleter(name)
	}
}

// clientExclusions binds the torrent client's category and tag filters for the
// Actor's last-moment re-check.
func clientExclusions(cfg *config.Config) func(triagearr.Torrent) []string {
	return func(t triagearr.Torrent) []string {
		return scorer.ClientExclusions(t.Category, t.Tags, cfg.TorrentClients.Qbittorrent)
	}
}

// errFilesKept refuses live runs when the operator asked to keep the files: a
// deletion that keeps them frees nothing, and deleting them anyway would ignore
// the setting.
var errFilesKept = errors.New("live runs need delete_with_files on the torrent client (Settings → Torrent connections)")

func newActor(cfg *config.Config, s *store.Store, qb *qbit.Client, reg *registry.Registry) (*actor.Actor, error) {
	if !cfg.TorrentClients.Qbittorrent.DeleteWithFiles {
		return nil, errFilesKept
	}
	return actor.New(actor.Options{
		Source:             s,
		Client:             qb,
		Deleter:            registryDeleter(reg),
		Exclusions:         clientExclusions(cfg),
		MaxDeletionsPerRun: cfg.Action.MaxDeletionsPerRun,
		InterActionDelay:   cfg.Action.InterActionDelay,
		AddImportExclusion: cfg.Action.AddImportExclusion,
	}), nil
}

// buildActor constructs an Actor for one-shot CLI invocations. It mirrors
// the lifecycle the daemon performs in buildEngine, but stays scoped to the
// caller (no goroutines, no SIGHUP).
func buildActor(cfg *config.Config, s *store.Store) (*actor.Actor, error) {
	treg, err := torrentregistry.BuildFromConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("building torrent client registry: %w", err)
	}
	active, ok := treg.Active()
	if !ok {
		return nil, errors.New("a torrent client must be enabled to run --live actions")
	}
	qb, ok := active.(*qbit.Client)
	if !ok {
		return nil, errors.New("only qbittorrent is supported as torrent client today")
	}
	reg, err := registry.BuildFromConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("building registry: %w", err)
	}
	return newActor(cfg, s, qb, reg)
}
