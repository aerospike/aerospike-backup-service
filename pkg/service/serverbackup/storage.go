package serverbackup

import (
	"fmt"
	"path"
	"strings"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	infomodels "github.com/aerospike/backup-go/pkg/asinfo/models"
)

// storageTypeS3 is the only object store the server writes backups to.
const storageTypeS3 = "aws-s3"

// toS3Storage returns the storage as S3, the only kind a server backup can use.
func toS3Storage(storage model.Storage) (*model.S3Storage, error) {
	s3Storage, ok := storage.(*model.S3Storage)
	if !ok {
		return nil, fmt.Errorf("server backup requires S3 storage, got %T", storage)
	}

	return s3Storage, nil
}

// withStorage returns common with the S3 location of the server backups in a folder of storage,
// relative to its path. ABS keeps each routine's backups in a folder named after it, as in scan
// mode, so that routines sharing a storage never see each other's backups. It carries no
// credentials: each node resolves its own through the AWS default credential chain, with the
// storage's profile.
func withStorage(
	common infomodels.RequestCommon,
	storage model.Storage,
	folder string,
) (infomodels.RequestCommon, error) {
	s3Storage, err := toS3Storage(storage)
	if err != nil {
		return infomodels.RequestCommon{}, err
	}

	common.Storage = storageTypeS3
	common.Path = folderPath(s3Storage, folder)
	common.Bucket = s3Storage.Bucket
	common.Region = s3Storage.S3Region
	common.Profile = s3Storage.S3Profile
	common.Endpoint = s3Storage.S3EndpointOverride

	return common, nil
}

// folderPath returns the key prefix of a folder of server backups in storage.
func folderPath(storage *model.S3Storage, folder string) string {
	return path.Join(storage.Path, folder)
}

// backupKey returns the key of a server backup: its folder, relative to the storage path, then
// its job id. It does not clean the key, so that Delete sees a malformed id as it is.
func backupKey(folder, jobID string) string {
	return strings.TrimPrefix(folder+"/"+jobID, "/")
}

// splitBackupKey splits the key of a server backup into its folder, empty at the root of the
// storage path, and its job id. A backup ABS made is in its routine's folder; one that another
// backup-go client made, such as absctl, can be in any folder.
func splitBackupKey(key string) (folder, jobID string) {
	folder, jobID = path.Split(key)

	return strings.TrimSuffix(folder, "/"), jobID
}
