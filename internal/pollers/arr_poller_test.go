package pollers_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Triagearr/Triagearr/internal/pollers"
	"github.com/Triagearr/Triagearr/internal/store"
	"github.com/Triagearr/Triagearr/internal/triagearr"
)

type fakeArr struct {
	name    string
	typ     triagearr.ArrType
	healthy bool
	items   []triagearr.MediaItem
}

func (f *fakeArr) Name() string            { return f.name }
func (f *fakeArr) Type() triagearr.ArrType { return f.typ }
func (f *fakeArr) Poll() bool              { return true }
func (f *fakeArr) Act() bool               { return false }
func (f *fakeArr) HealthCheck(_ context.Context) error {
	if !f.healthy {
		return errors.New("unhealthy")
	}
	return nil
}
func (f *fakeArr) ListMedia(_ context.Context) ([]triagearr.MediaItem, error) {
	return f.items, nil
}
func (f *fakeArr) DeleteMedia(_ context.Context, _ triagearr.MediaID, _ triagearr.DeleteOpts) error {
	return errors.New("not used in test")
}

// fakeRichArr adds the optional FileLister + ImportLister capabilities so the
// file-fanout and import-sync branches of pollOne/syncImports are exercised.
type fakeRichArr struct {
	fakeArr
	filesByMedia map[triagearr.MediaID][]triagearr.MediaFile
	imports      []triagearr.ImportRecord
	gotSince     []int64
}

func (f *fakeRichArr) ListMediaFiles(_ context.Context, id triagearr.MediaID) ([]triagearr.MediaFile, error) {
	return f.filesByMedia[id], nil
}

func (f *fakeRichArr) ListImports(_ context.Context, since int64) ([]triagearr.ImportRecord, error) {
	f.gotSince = append(f.gotSince, since)
	var out []triagearr.ImportRecord
	for _, r := range f.imports {
		if r.HistoryID > since {
			out = append(out, r)
		}
	}
	return out, nil
}

func openStoreForArrTest(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	require.NoError(t, s.Migrate(context.Background()))
	return s
}

func TestArrPoller_HealthyInstancePersistsMedia(t *testing.T) {
	s := openStoreForArrTest(t)
	fa := &fakeArr{
		name: "sonarr", typ: triagearr.ArrTypeSonarr, healthy: true,
		items: []triagearr.MediaItem{
			{ID: 1, ArrType: triagearr.ArrTypeSonarr, Title: "S1"},
			{ID: 2, ArrType: triagearr.ArrTypeSonarr, Title: "S2"},
		},
	}
	p := &pollers.ArrPoller{
		Instances: []triagearr.ArrInstance{fa},
		URLs:      map[string]string{pollers.URLKey(triagearr.ArrTypeSonarr): "http://sonarr"},
		Store:     s,
		Interval:  time.Hour,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	require.Eventually(t, func() bool {
		n, err := s.CountMedia(context.Background(), triagearr.ArrTypeSonarr)
		return err == nil && n == 2
	}, 2*time.Second, 10*time.Millisecond)

	rows, err := s.ListArrInstances(context.Background())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.True(t, rows[0].Healthy)
	require.Equal(t, "http://sonarr", rows[0].URL)

	cancel()
	<-done
}

func TestArrPoller_SyncsFilesAndImports(t *testing.T) {
	s := openStoreForArrTest(t)

	// Pre-seed a higher history_id so we can prove syncImports asks for the delta.
	require.NoError(t, s.UpsertArrImport(context.Background(), triagearr.ArrTypeSonarr,
		triagearr.ImportRecord{HistoryID: 10, FileID: 1, DownloadID: "h0", ImportedAt: time.Now()}))

	fa := &fakeRichArr{
		fakeArr: fakeArr{
			name: "sonarr", typ: triagearr.ArrTypeSonarr, healthy: true,
			items: []triagearr.MediaItem{{ID: 7, ArrType: triagearr.ArrTypeSonarr, Title: "S"}},
		},
		filesByMedia: map[triagearr.MediaID][]triagearr.MediaFile{
			7: {{ArrType: triagearr.ArrTypeSonarr, FileID: 100, MediaID: 7, Path: "/m/s.mkv", Size: 5}},
		},
		imports: []triagearr.ImportRecord{
			{HistoryID: 10, FileID: 1, DownloadID: "h0", ImportedAt: time.Now()},
			{HistoryID: 11, FileID: 100, DownloadID: "habc", ImportedPath: "/m/s.mkv", ImportedAt: time.Now()},
		},
	}
	p := &pollers.ArrPoller{
		Instances: []triagearr.ArrInstance{fa},
		URLs:      map[string]string{pollers.URLKey(triagearr.ArrTypeSonarr): "http://sonarr"},
		Store:     s,
		Interval:  time.Hour,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	require.Eventually(t, func() bool {
		n, err := s.CountArrImports(context.Background(), triagearr.ArrTypeSonarr)
		return err == nil && n == 2 // the seeded one + the new delta record
	}, 2*time.Second, 10*time.Millisecond)

	cancel()
	<-done

	require.Equal(t, int64(9), fa.gotSince[0], "ListImports is asked only for the delta, from the last import stored")
	require.NotContains(t, fa.gotSince, int64(0))

	mf, err := s.ListMediaFilesByMedia(context.Background(), triagearr.ArrTypeSonarr, 7)
	require.NoError(t, err)
	require.Len(t, mf, 1)
	require.Equal(t, int64(100), mf[0].FileID)
}

// A reinstalled or restored *arr starts its history over and reuses the file IDs:
// what was remembered would name other titles.
func TestArrPoller_HistoryStartedOver_ForgetsTheOldImports(t *testing.T) {
	now := time.Now()
	stored := []triagearr.ImportRecord{
		{HistoryID: 9, FileID: 1, DownloadID: "old1", ImportedAt: now},
		{HistoryID: 10, FileID: 2, DownloadID: "old2", ImportedAt: now},
	}
	for name, tc := range map[string]struct {
		history []triagearr.ImportRecord
		want    int
		last    triagearr.Hash
	}{
		"behind":        {[]triagearr.ImportRecord{{HistoryID: 3, FileID: 2, DownloadID: "new", ImportedAt: now}}, 1, "new"},
		"already_past":  {[]triagearr.ImportRecord{{HistoryID: 10, FileID: 2, DownloadID: "new1", ImportedAt: now}, {HistoryID: 12, FileID: 3, DownloadID: "new2", ImportedAt: now}}, 2, "new2"},
		"empty":         {nil, 0, ""},
		"title_removed": {stored[:1], 1, "old1"},
		"unchanged":     {stored, 2, "old2"},
	} {
		t.Run(name, func(t *testing.T) {
			s := openStoreForArrTest(t)
			require.NoError(t, s.UpsertArrImports(context.Background(), triagearr.ArrTypeSonarr, stored))
			notify := make(chan struct{}, 1)
			p := &pollers.ArrPoller{
				Instances: []triagearr.ArrInstance{&fakeRichArr{fakeArr: fakeArr{name: "sonarr", typ: triagearr.ArrTypeSonarr, healthy: true}, imports: tc.history}},
				URLs:      map[string]string{},
				Store:     s,
				Interval:  time.Hour,
				Notify:    notify,
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- p.Run(ctx) }()
			select {
			case <-notify:
			case <-time.After(5 * time.Second):
				t.Error("no tick")
			}
			cancel()
			<-done

			n, err := s.CountArrImports(context.Background(), triagearr.ArrTypeSonarr)
			require.NoError(t, err)
			require.Equal(t, tc.want, n)
			last, err := s.LastArrImport(context.Background(), triagearr.ArrTypeSonarr)
			require.NoError(t, err)
			require.Equal(t, tc.last, last.DownloadID)
		})
	}
}

func TestArrPoller_UnhealthyInstanceSkipsListMedia(t *testing.T) {
	s := openStoreForArrTest(t)
	fa := &fakeArr{
		name: "radarr", typ: triagearr.ArrTypeRadarr, healthy: false,
		items: []triagearr.MediaItem{{ID: 99, ArrType: triagearr.ArrTypeRadarr, Title: "Should not land"}},
	}
	p := &pollers.ArrPoller{
		Instances: []triagearr.ArrInstance{fa},
		URLs:      map[string]string{},
		Store:     s,
		Interval:  time.Hour,
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Run(ctx) }()

	require.Eventually(t, func() bool {
		rows, _ := s.ListArrInstances(context.Background())
		return len(rows) == 1 && !rows[0].Healthy
	}, 2*time.Second, 10*time.Millisecond)

	n, err := s.CountMedia(context.Background(), triagearr.ArrTypeRadarr)
	require.NoError(t, err)
	require.Equal(t, 0, n, "unhealthy instance must not have media inserted")

	cancel()
	<-done
}

func TestArrPoller_PrunesVanishedFilesAndMedia(t *testing.T) {
	ctx := context.Background()
	s := openStoreForArrTest(t)
	file := func(id, media int64) triagearr.MediaFile {
		return triagearr.MediaFile{ArrType: triagearr.ArrTypeRadarr, FileID: id, MediaID: triagearr.MediaID(media), Path: "/m"}
	}
	item := func(id int64) triagearr.MediaItem {
		return triagearr.MediaItem{ID: triagearr.MediaID(id), ArrType: triagearr.ArrTypeRadarr, Title: "x"}
	}
	arr := &fakeRichArr{
		fakeArr:      fakeArr{typ: triagearr.ArrTypeRadarr, healthy: true, items: []triagearr.MediaItem{item(1), item(2)}},
		filesByMedia: map[triagearr.MediaID][]triagearr.MediaFile{1: {file(10, 1)}, 2: {file(20, 2)}},
	}
	poll := func() {
		runCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancel()
		p := &pollers.ArrPoller{Instances: []triagearr.ArrInstance{arr}, Store: s, Interval: time.Hour}
		require.NoError(t, p.Run(runCtx))
	}
	files := func(media int64) []int64 {
		rows, err := s.ListMediaFilesByMedia(ctx, triagearr.ArrTypeRadarr, triagearr.MediaID(media))
		require.NoError(t, err)
		ids := make([]int64, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.FileID)
		}
		return ids
	}
	poll()
	require.Equal(t, []int64{10}, files(1))
	require.Equal(t, []int64{20}, files(2))

	// Movie 1 upgraded (new file id), movie 2 removed from the library.
	arr.items = []triagearr.MediaItem{item(1)}
	arr.filesByMedia = map[triagearr.MediaID][]triagearr.MediaFile{1: {file(11, 1)}}
	poll()
	require.Equal(t, []int64{11}, files(1))
	require.Empty(t, files(2))
	n, err := s.CountMedia(ctx, triagearr.ArrTypeRadarr)
	require.NoError(t, err)
	require.Equal(t, 1, n)

	// An empty answer must not wipe the map.
	arr.items = nil
	poll()
	require.Equal(t, []int64{11}, files(1))
}
