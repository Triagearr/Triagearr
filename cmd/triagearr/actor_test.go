package main

import (
	"errors"
	"testing"

	"github.com/Triagearr/Triagearr/internal/config"
	"github.com/Triagearr/Triagearr/internal/triagearr"
)

func TestNewActor_RefusesToKeepFiles(t *testing.T) {
	if _, err := newActor(&config.Config{}, nil, nil, nil); !errors.Is(err, errFilesKept) {
		t.Fatalf("err = %v, want errFilesKept", err)
	}
}

func TestClientExclusions(t *testing.T) {
	cfg := &config.Config{}
	cfg.TorrentClients.Qbittorrent.TagsExclude = []string{"triagearr-keep"}
	got := clientExclusions(cfg)(triagearr.Torrent{Tags: "x, triagearr-keep"})
	if len(got) != 1 || got[0] != "qbit_tag:triagearr-keep" {
		t.Fatalf("exclusions = %v", got)
	}
}
