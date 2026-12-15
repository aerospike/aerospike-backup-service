package service

import (
	"testing"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	"github.com/stretchr/testify/assert"
)

func TestRoutineFilter_String(t *testing.T) {
	routine := &model.BackupRoutine{
		Name:    "routine-1",
		Storage: &model.LocalStorage{Path: "/data"},
	}

	str := NewFullBackupFilter(routine).Last().String()

	assert.Contains(t, str, "routine: routine-1")
	assert.Contains(t, str, "storage: LocalStorage(Path: /data)")
	assert.Contains(t, str, "type: full")
	assert.Contains(t, str, "last: true")
	assert.Contains(t, str, "timebounds: NA")
}

func TestPathFilter_String(t *testing.T) {
	storage := &model.LocalStorage{Path: "/data"}
	filter := NewPathFilter("some/path", storage)

	str := filter.String()

	assert.Contains(t, str, "path: some/path")
	assert.Contains(t, str, "storage: LocalStorage(Path: /data)")
	assert.Contains(t, str, "timebounds: NA")
}
