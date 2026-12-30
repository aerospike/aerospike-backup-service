package serverbackup

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/service/storage"
	"github.com/aerospike/backup-go/pkg/server/lister"
	listermodels "github.com/aerospike/backup-go/pkg/server/lister/models"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awsS3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// fakeSource serves fixed metadata and counts, and records the folder it was opened on and which
// backups' counts were read.
type fakeSource struct {
	metadata []listermodels.Metadata
	stats    map[string]listermodels.Statistics
	statsErr error

	mu        sync.Mutex
	folder    string
	statsRead []string
}

func (f *fakeSource) FetchAllMetadata(context.Context) ([]listermodels.Metadata, error) {
	return f.metadata, nil
}

func (f *fakeSource) GetMetadata(_ context.Context, backupID string) (listermodels.Metadata, error) {
	i := slices.IndexFunc(f.metadata, func(m listermodels.Metadata) bool { return m.BackupID == backupID })
	if i < 0 {
		return listermodels.Metadata{}, lister.ErrMetadataNotFound
	}

	return f.metadata[i], nil
}

func (f *fakeSource) GetStatistics(_ context.Context, backupID string) (listermodels.Statistics, error) {
	f.mu.Lock()
	f.statsRead = append(f.statsRead, backupID)
	f.mu.Unlock()

	return f.stats[backupID], f.statsErr
}

func (f *fakeSource) open(_ context.Context, _ model.Storage, folder string) (backupSource, error) {
	f.mu.Lock()
	f.folder = folder
	f.mu.Unlock()

	return f, nil
}

func (f *fakeSource) catalog() *catalog {
	return &catalog{sources: f}
}

// Ids of the backups the catalog tests list, shaped like the job ids the listing accepts.
const (
	idFull       = "261028T120000-full"
	idFullEmpty  = "261028T120000-fule"
	idFullBaz    = "261028T120000-fbaz"
	idIncr       = "261028T121000-incr"
	idIncr1      = "261028T121000-inc1"
	idIncr2Empty = "261028T122000-inc2"
	idIncr3      = "261028T124000-inc3"
	idIncr4Empty = "261028T125000-inc4"
	idIncrEmpty  = "261028T121000-ince"
)

var catalogStart = time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC)

func catalogAt(minutes int) time.Time { return catalogStart.Add(time.Duration(minutes) * time.Minute) }

// fullMetadata returns the metadata of a complete full backup sealed at created.
func fullMetadata(id, namespace string, created time.Time) listermodels.Metadata {
	return listermodels.Metadata{
		BackupID: id, Namespace: namespace, Status: listermodels.BackupStatusComplete,
		ModifiedBeforeUnixS: created.Unix(),
	}
}

// incrMetadata returns the metadata of a complete incremental backup from from to created.
func incrMetadata(id, namespace string, from, created time.Time) listermodels.Metadata {
	m := fullMetadata(id, namespace, created)
	m.ModifiedAfterUnixS = from.Unix()

	return m
}

// nonEmpty is the counts of a backup that holds records.
var nonEmpty = listermodels.Statistics{
	RecordCount: 3, IncrRecordCount: 1, ChangeRecordCount: 2, ByteCount: 300, FileCount: 4, IndexCount: 2, UDFCount: 1,
}

func keys(backups []model.BackupDetails) []string {
	keys := make([]string, 0, len(backups))
	for _, b := range backups {
		keys = append(keys, b.Key)
	}

	return keys
}

func TestCatalog_GetBackups_Counts(t *testing.T) {
	t.Parallel()

	source := &fakeSource{
		metadata: []listermodels.Metadata{fullMetadata(idFull, "bar", catalogAt(0))},
		stats:    map[string]listermodels.Statistics{idFull: nonEmpty},
	}
	st := &model.S3Storage{Bucket: "bucket"}
	routine := &model.BackupRoutine{Name: "routine", Storage: st}

	backups, err := source.catalog().GetBackups(t.Context(), service.NewFullBackupFilter(routine))

	require.NoError(t, err)
	require.Len(t, backups, 1)
	// The record count is the base round's alone: the other two re-read records it holds.
	assert.Equal(t, model.BackupMetadata{
		Created:             catalogAt(0),
		Namespace:           "bar",
		RecordCount:         3,
		ByteCount:           300,
		FileCount:           4,
		SecondaryIndexCount: 2,
		UDFCount:            1,
		Compression:         model.CompressionModeNone,
		Encryption:          model.EncryptionModeNone,
	}, backups[0].BackupMetadata)
	assert.Equal(t, "routine/"+idFull, backups[0].Key)
}

func TestCatalog_GetBackups(t *testing.T) {
	t.Parallel()

	metadata := []listermodels.Metadata{
		fullMetadata(idFullEmpty, "bar", catalogAt(0)),
		incrMetadata(idIncr1, "bar", catalogAt(0), catalogAt(10)),
		incrMetadata(idIncr2Empty, "bar", catalogAt(10), catalogAt(20)),
		{BackupID: "aborted", Namespace: "bar", Status: listermodels.BackupStatusAborted},
		fullMetadata(idFull, "bar", catalogAt(30)),
		incrMetadata(idIncr3, "bar", catalogAt(30), catalogAt(40)),
		incrMetadata(idIncr4Empty, "bar", catalogAt(40), catalogAt(50)),
	}
	stats := map[string]listermodels.Statistics{idFull: nonEmpty, idIncr1: nonEmpty, idIncr3: nonEmpty}
	routine := &model.BackupRoutine{Name: "routine", Storage: &model.S3Storage{}}

	tests := []struct {
		name          string
		filter        *service.RoutineFilter
		want          []string
		wantStatsRead []string
	}{
		{
			name:          "full backups, an empty one too",
			filter:        service.NewFullBackupFilter(routine),
			want:          []string{"routine/" + idFullEmpty, "routine/" + idFull},
			wantStatsRead: []string{idFullEmpty, idFull},
		},
		{
			name:   "incremental backups, the empty ones too",
			filter: service.NewIncrementalBackupFilter(routine),
			want: []string{
				"routine/" + idIncr1, "routine/" + idIncr2Empty, "routine/" + idIncr3, "routine/" + idIncr4Empty,
			},
			wantStatsRead: []string{idIncr1, idIncr2Empty, idIncr3, idIncr4Empty},
		},
		{
			name:          "counts read only within the time bounds",
			filter:        service.NewIncrementalBackupFilter(routine).WithFromTime(catalogAt(15)),
			want:          []string{"routine/" + idIncr2Empty, "routine/" + idIncr3, "routine/" + idIncr4Empty},
			wantStatsRead: []string{idIncr2Empty, idIncr3, idIncr4Empty},
		},
		{
			name:          "last full backup",
			filter:        service.NewFullBackupFilter(routine).Last(),
			want:          []string{"routine/" + idFull},
			wantStatsRead: []string{idFull},
		},
		{
			name:          "last incremental backup, an empty one too",
			filter:        service.NewIncrementalBackupFilter(routine).Last(),
			want:          []string{"routine/" + idIncr4Empty},
			wantStatsRead: []string{idIncr4Empty},
		},
		{
			name:   "no last incremental backup out of the time bounds",
			filter: service.NewIncrementalBackupFilter(routine).WithFromTime(catalogAt(55)).Last(),
			want:   []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			source := &fakeSource{metadata: metadata, stats: stats}

			backups, err := source.catalog().GetBackups(t.Context(), tt.filter)

			require.NoError(t, err)
			assert.Equal(t, tt.want, keys(backups))
			assert.Equal(t, tt.wantStatsRead, source.statsRead)
		})
	}
}

// TestCatalog_AllBackups checks that every committed backup with a job id is listed and that no
// counts are read for it. A malformed id in a metadata file would name another folder.
func TestCatalog_AllBackups(t *testing.T) {
	t.Parallel()

	source := &fakeSource{metadata: []listermodels.Metadata{
		fullMetadata(idFull, "bar", catalogAt(0)),
		incrMetadata(idIncrEmpty, "bar", catalogAt(0), catalogAt(10)),
		{BackupID: "aborted", Namespace: "bar", Status: listermodels.BackupStatusAborted},
		fullMetadata(idFullBaz, "baz", catalogAt(20)),
		fullMetadata("../other/"+idFull, "bar", catalogAt(30)),
	}}
	routine := &model.BackupRoutine{Name: "routine", Storage: &model.S3Storage{}}

	backups, err := source.catalog().AllBackups(t.Context(), routine.Storage, routine.Name)

	require.NoError(t, err)
	assert.Equal(t, []string{"routine/" + idFull, "routine/" + idIncrEmpty, "routine/" + idFullBaz}, keys(backups))
	assert.Empty(t, source.statsRead)
}

func TestCatalog_Delete(t *testing.T) {
	t.Parallel()

	backupStorage := &model.S3Storage{}
	key := "routine/" + fullID

	tests := []struct {
		name       string
		key        string
		wantDelete bool
		deleteErr  error
		wantErr    string
	}{
		{name: "the folder of the backup", key: key, wantDelete: true},
		{
			name: "the storage refuses", key: key, wantDelete: true, deleteErr: errors.New("denied"),
			wantErr: "denied",
		},
		// Without a job id the key is the folder of all the routine's backups.
		{name: "no job id", key: "routine/", wantErr: `"" is not a job id`},
		{name: "a path for a job id", key: "routine/../other", wantErr: `"other" is not a job id`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			operations := storage.NewMockOperations(gomock.NewController(t))
			if tt.wantDelete {
				operations.EXPECT().DeleteFolder(t.Context(), backupStorage, tt.key).Return(tt.deleteErr)
			}

			c := &catalog{operations: operations}

			err := c.Delete(t.Context(), backupStorage, tt.key)

			assert.True(t, c.locks.Get("routine").TryLock(), "the routine stayed locked after the delete")
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestCatalog_Delete_LocksReads checks that no read of the routine's backups runs while one of
// them is deleted.
func TestCatalog_Delete_LocksReads(t *testing.T) {
	t.Parallel()

	operations := storage.NewMockOperations(gomock.NewController(t))
	c := &catalog{operations: operations}

	operations.EXPECT().DeleteFolder(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, model.Storage, string) error {
			assert.False(t, c.locks.Get("routine").TryRLock(), "a read could start during the delete")

			return nil
		})

	require.NoError(t, c.Delete(t.Context(), &model.S3Storage{}, "routine/"+fullID))
}

// probedSource calls onRead whenever the catalog reads metadata from it.
type probedSource struct {
	*fakeSource
	onRead func()
}

func (p *probedSource) FetchAllMetadata(ctx context.Context) ([]listermodels.Metadata, error) {
	p.onRead()

	return p.fakeSource.FetchAllMetadata(ctx)
}

func (p *probedSource) GetMetadata(ctx context.Context, backupID string) (listermodels.Metadata, error) {
	p.onRead()

	return p.fakeSource.GetMetadata(ctx, backupID)
}

func (p *probedSource) open(context.Context, model.Storage, string) (backupSource, error) {
	return p, nil
}

// TestCatalog_Reads_LockTheRoutine checks that no backup of the routine can be deleted while its
// backups are read, and that a read leaves the routine unlocked.
func TestCatalog_Reads_LockTheRoutine(t *testing.T) {
	t.Parallel()

	routine := &model.BackupRoutine{Name: "routine", Storage: &model.S3Storage{}}

	tests := []struct {
		name string
		read func(ctx context.Context, c *catalog) error
	}{
		{name: "GetBackups", read: func(ctx context.Context, c *catalog) error {
			_, err := c.GetBackups(ctx, service.NewFullBackupFilter(routine))
			return err
		}},
		{name: "GetBackup", read: func(ctx context.Context, c *catalog) error {
			_, err := c.GetBackup(ctx, routine.Storage, "routine/"+fullID)
			return err
		}},
		{name: "AllBackups", read: func(ctx context.Context, c *catalog) error {
			_, err := c.AllBackups(ctx, routine.Storage, routine.Name)
			return err
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			source := &probedSource{fakeSource: &fakeSource{
				metadata: []listermodels.Metadata{fullMetadata(fullID, "bar", catalogAt(0))},
			}}
			c := &catalog{sources: source}
			lock := c.locks.Get("routine")
			reads := 0
			source.onRead = func() {
				reads++
				assert.False(t, lock.TryLock(), "a backup could be deleted during the read")
			}

			require.NoError(t, tt.read(t.Context(), c))

			assert.Positive(t, reads)
			assert.True(t, lock.TryLock(), "the routine stayed locked after the read")
		})
	}
}

// A backup whose counts cannot be read fails the listing rather than pass for empty.
func TestCatalog_GetBackups_StatisticsFail(t *testing.T) {
	t.Parallel()

	source := &fakeSource{
		metadata: []listermodels.Metadata{incrMetadata(idIncr, "bar", catalogAt(0), catalogAt(10))},
		statsErr: errors.New("storage down"),
	}
	routine := &model.BackupRoutine{Name: "routine", Storage: &model.S3Storage{}}

	for _, filter := range []*service.RoutineFilter{
		service.NewIncrementalBackupFilter(routine),
		service.NewIncrementalBackupFilter(routine).Last(),
	} {
		backups, err := source.catalog().GetBackups(t.Context(), filter)

		require.EqualError(t, err, "failed to read the counts of server backup "+idIncr+": storage down")
		assert.Nil(t, backups)
	}
}

// TestCatalog_GetBackup checks that a backup is read from the folder its key names, whether ABS
// made it in a routine's folder or absctl made it anywhere in the storage.
func TestCatalog_GetBackup(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		key        string
		wantFolder string
	}{
		{name: "routine folder", key: "routine/" + fullID, wantFolder: "routine"},
		{name: "nested folder", key: "exports/q4/" + fullID, wantFolder: "exports/q4"},
		{name: "storage root", key: fullID, wantFolder: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			metadata := incrMetadata(fullID, "bar", catalogAt(0), catalogAt(10))
			metadata.AchievedConsistency = listermodels.AchievedConsistencyFuzzy
			source := &fakeSource{
				metadata: []listermodels.Metadata{metadata},
				stats:    map[string]listermodels.Statistics{fullID: nonEmpty},
			}

			backup, err := source.catalog().GetBackup(t.Context(), &model.S3Storage{}, tt.key)

			require.NoError(t, err)
			assert.Equal(t, tt.wantFolder, source.folder)
			assert.Equal(t, tt.key, backup.Key)
			assert.Equal(t, catalogAt(0), backup.From)
			assert.Equal(t, catalogAt(10), backup.Created)
			assert.Equal(t, model.BackupConsistencyFuzzy, backup.Consistency)
			assert.Empty(t, source.statsRead, "restore reads no counts")
		})
	}
}

// s3ClientOf provides the one S3 client it holds.
type s3ClientOf struct{ client *awsS3.Client }

func (p s3ClientOf) GetClient(context.Context, *model.S3Storage) (*awsS3.Client, error) {
	return p.client, nil
}

// TestListerOpener_Folder checks that a backup is read under the storage path and its folder.
func TestListerOpener_Folder(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		folder   string
		wantPath string
	}{
		{name: "routine folder", folder: "routine", wantPath: "/bucket/backups/routine/" + fullID + "/metadata.json"},
		{name: "nested folder", folder: "exports/q4", wantPath: "/bucket/backups/exports/q4/" + fullID + "/metadata.json"},
		{name: "storage root", folder: "", wantPath: "/bucket/backups/" + fullID + "/metadata.json"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			requested := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case requested <- r.URL.Path:
				default:
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(server.Close)

			client := awsS3.New(awsS3.Options{
				Region:       "us-east-1",
				BaseEndpoint: aws.String(server.URL),
				UsePathStyle: true,
				Credentials:  credentials.NewStaticCredentialsProvider("key", "secret", ""),
			})
			st := &model.S3Storage{Bucket: "bucket", S3Region: "us-east-1", Path: "backups"}

			source, err := newListerOpener(s3ClientOf{client}).open(t.Context(), st, tt.folder)
			require.NoError(t, err)

			_, err = source.GetMetadata(t.Context(), fullID)
			require.Error(t, err, "the server holds no metadata")
			assert.Equal(t, tt.wantPath, <-requested)
		})
	}
}

func TestFinishedTime(t *testing.T) {
	t.Parallel()

	// 2026-11-18T12:00:00.250Z in Citrusleaf epoch ms (since 2010-01-01).
	const consistentMs = 532699200250
	want := time.Date(2026, 11, 18, 12, 0, 0, 250_000_000, time.UTC)

	tests := []struct {
		name     string
		metadata listermodels.Metadata
		want     time.Time
	}{
		{name: "strict backup at its checkpoint", metadata: listermodels.Metadata{CheckpointMs: consistentMs}, want: want},
		{name: "fuzzy backup at the end of its base scan",
			metadata: listermodels.Metadata{BaseScanEndMs: consistentMs}, want: want},
		{name: "neither recorded"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, finishedTime(tt.metadata))
		})
	}
}
