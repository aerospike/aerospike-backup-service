//go:build integration

package integration

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto/decoder"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/model"
	as "github.com/aerospike/aerospike-client-go/v8"
	"github.com/aerospike/aerospike-client-go/v8/types"
	"github.com/aerospike/backup-go/pkg/asinfo"
	listermodels "github.com/aerospike/backup-go/pkg/server/lister/models"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsS3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Environment variables naming the Aerospike server build ServerBuildSuite runs. Server-side
// backup is not in a published image yet, so the suite runs a locally built asd, or an
// unpublished image of a server branch that has it. Unset, the files default to where the server
// repositories build them under ~/work; the suite skips when they are not there.
const (
	// envServerImage is an image whose asd has server-side backup. Set, the suite starts it in
	// place of the asd binary.
	envServerImage = "ABS_IT_SERVER_IMAGE"
	// envServerBinary is the path of the asd binary, built for Linux on the Docker host's
	// architecture.
	envServerBinary = "ABS_IT_ASD_BINARY"
	// envFeaturesConf is the path of the Enterprise feature key file asd starts with.
	envFeaturesConf = "ABS_IT_FEATURES_CONF"
)

// linuxArch maps the Go architecture to the one the server build names its output after.
//
//nolint:gochecknoglobals // a table.
var linuxArch = map[string]string{"arm64": "aarch64", "amd64": "x86_64"}

const (
	// serverBuildImage provides the libraries asd links against: the image the server
	// is built in. It exists only where the server is built, so pullImages skips it.
	serverBuildImage = "aerospike-builder:latest"
	serverPort       = "3000/tcp"
	// serverStartTimeout bounds how long asd takes to format its device and serve.
	serverStartTimeout = time.Minute

	// serverNamespace is the namespace backed up and restored, defined in serverConf.
	serverNamespace = "bar"
	// otherNamespace is the second namespace serverConf defines.
	otherNamespace = "baz"
	// serverJobTimeout bounds how long a server backup or restore job may take.
	serverJobTimeout = 2 * time.Minute
	// serverInfoTimeout bounds the tests' info commands, truncates included. The node can take
	// seconds to answer one that changes SMD, such as a truncate undo right after a backup.
	serverInfoTimeout = 10 * time.Second
	// truncatePollInterval is how often emptyNamespace asks whether a truncate, which takes
	// milliseconds, has ended.
	truncatePollInterval = 20 * time.Millisecond
	// straySet holds the record a strict restore must remove.
	straySet = "stray"
	// s3Profile names the MinIO credentials in the shared AWS credentials file. The server
	// takes no keys in its commands: the node reads this profile from its own
	// ~/.aws/credentials, and ABS reads it from the file SetupTest writes.
	s3Profile = "abs-minio"

	// The roles of server-side backup and restore, which the node has with --preview backup-restore.
	backupAdminRole  = "backup-admin"
	restoreAdminRole = "restore-admin"

	// serverBackupUser is the user ABS logs in to the node as.
	serverBackupUser     = "abs"
	serverBackupPassword = "abs-s3cr3t"
	// roleViolation starts the node's answer to a command the user's roles do not allow.
	roleViolation = "ERROR:81:"
	// unknownServerJob is a job id no backup has.
	unknownServerJob = "250101T000000-none"
)

// serverBackupRoles are the roles server-side backup and strict restore need: a strict restore
// clears the namespace first, which takes truncate.
//
//nolint:gochecknoglobals // a constant list.
var serverBackupRoles = []string{backupAdminRole, restoreAdminRole, truncateRole}

// grantCheckCommands need backup-admin, restore-admin and truncate in turn, and change nothing on
// a node with no job running and nothing truncated.
//
//nolint:gochecknoglobals // a constant list.
var grantCheckCommands = []string{
	"backup-abort:job-id=" + unknownServerJob,
	"restore-open:namespace=" + otherNamespace,
	"truncate-namespace-undo:namespace=" + otherNamespace,
}

// serverAdminRoles are the roles the suite's own calls need: seeding and checking data, indexes,
// UDFs, truncates, and aborting the jobs a test leaves behind.
//
//nolint:gochecknoglobals // a constant list.
var serverAdminRoles = []string{readWriteRole, "data-admin", truncateRole, backupAdminRole, restoreAdminRole}

// serverConf is the configuration of the node ServerBuildSuite starts.
//
//go:embed testdata/server_backup_aerospike.conf
var serverConf string

// ServerBuildSuite backs up a single-node cluster running a locally built server and restores
// into the same cluster, through a MinIO bucket both the node and ABS reach. A restore proves
// itself by what it changes, so a test changes or empties the namespace between the backup and
// the restore. The cluster and MinIO are started once for the suite.
//
// Security is on (B21): ABS logs in as serverBackupUser, which holds only serverBackupRoles, so
// every test proves those roles suffice. The suite's own client logs in as the admin superuser.
type ServerBuildSuite struct {
	Suite

	// s3Endpoint is the MinIO endpoint, reachable from this host and from containers.
	s3Endpoint string
}

// SetupSuite starts the cluster and MinIO, or skips the suite when the server build is not
// configured.
func (s *ServerBuildSuite) SetupSuite() {
	featuresConf := s.serverBuildFile(envFeaturesConf, "work/aerospike-server-enterprise/etc/features.conf")
	image, binds := s.serverNodeImage()

	s.seedNode, s.client = s.startServerBuild(image, append(binds, featuresConf+":/etc/aerospike/features.conf:ro"))
	s.s3Endpoint = s.startSharedMinIO()
}

// serverNodeImage returns the image the node starts and the binds it needs: the envServerImage
// image as it is, or else the local asd binary in the image it was built in.
func (s *ServerBuildSuite) serverNodeImage() (string, []string) {
	if image := os.Getenv(envServerImage); image != "" {
		return image, nil
	}

	binary := s.serverBuildFile(envServerBinary,
		"work/aerospike-server/target/Linux-"+linuxArch[runtime.GOARCH]+"/bin/asd")

	return serverBuildImage, []string{binary + ":/usr/bin/asd:ro"}
}

// SetupTest ends the backups left running, empties the namespaces and gives ABS the s3Profile
// credentials.
func (s *ServerBuildSuite) SetupTest() {
	s.skipOtherShards()

	credentialsFile := filepath.Join(s.T().TempDir(), "credentials")
	s.Require().NoError(os.WriteFile(credentialsFile, []byte(awsCredentials()), 0o600))
	s.T().Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsFile)

	s.abortRunningBackups()

	for _, ns := range []string{serverNamespace, otherNamespace} {
		s.emptyNamespace(ns)
	}
}

// abortRunningBackups aborts the backup jobs running on the cluster and waits for them to
// end. A server backup outlives the ABS that started it, so a test that ends while one runs would
// leave it running into the next test.
func (s *ServerBuildSuite) abortRunningBackups() {
	aborted := make(map[string]bool)
	ok := s.eventually(serverJobTimeout, pollInterval, func() bool {
		running := false
		for id, job := range statusRows(s.info("backup-status")) {
			if serverJobEnded(job["state"]) {
				continue
			}

			running = true
			if !aborted[id] {
				s.info("backup-abort:job-id=" + id)
				aborted[id] = true
			}
		}

		return !running
	})
	s.Require().True(ok, "backup jobs still running %s after they were aborted", serverJobTimeout)
}

// serverJobEnded reports whether state is one a server job ends in.
func serverJobEnded(state string) bool {
	return slices.Contains([]string{"COMPLETE", "FAILED", "ABORTED"}, state)
}

// serverBuildFile returns the path in env, or else defaultPath under the home directory. It
// skips the suite when the file does not exist.
func (s *ServerBuildSuite) serverBuildFile(env, defaultPath string) string {
	file := os.Getenv(env)
	if file == "" {
		home, err := os.UserHomeDir()
		s.Require().NoError(err)
		file = filepath.Join(home, defaultPath)
	}

	if _, err := os.Stat(file); err != nil { //nolint:gosec // the developer names the file to run
		s.T().Skipf("server build file %s not found (set %s to its path): %v", file, env, err)
	}

	return file
}

// serverBackupConfig switches ABS to server backup mode, from the cluster's serverNamespace into
// a path of the MinIO bucket of the test's own.
func (s *ServerBuildSuite) serverBackupConfig(c *dto.Config) {
	c.ServiceConfig.Backup = &dto.BackupCommonConfig{BackupMode: dto.BackupModeServer}
	c.AerospikeClusters[clusterName].UseServicesAlternate = nil
	c.AerospikeClusters[clusterName].Credentials = &dto.Credentials{
		User:     serverBackupUser,
		Password: serverBackupPassword,
	}
	c.Storage[storageName] = &dto.Storage{S3Storage: &dto.S3Storage{
		Bucket:             s3Bucket,
		S3Region:           s3Region,
		S3EndpointOverride: s.s3Endpoint,
		S3Profile:          s3Profile,
		Path:               dto.Path(s.storagePath()),
	}}
	c.BackupRoutines[routineName].Namespaces = new([]dto.NamespaceName{serverNamespace})
	// The base configuration's retention deletes the incremental backups after every full one.
	c.BackupPolicies[policyName].RetentionPolicy = nil
}

// storagePath is the path of the running test in the bucket. The tests share the bucket: each
// lists only the backups it made.
func (s *ServerBuildSuite) storagePath() string {
	return strings.ReplaceAll(s.T().Name(), "/", "-")
}

// backupObjects returns the objects in folder of the server backup at key under storagePath, by
// object key.
func (s *ServerBuildSuite) backupObjects(storagePath, key, folder string) map[string][]byte {
	return s.s3Objects(s.s3Endpoint, path.Join(storagePath, key, folder)+"/")
}

// seedServerBackup writes a server backup of the routine to the bucket under storagePath: its
// metadata and one data file, without the server taking it. It returns the backup's key.
func (s *ServerBuildSuite) seedServerBackup(storagePath string, metadata listermodels.Metadata) string {
	content, err := decoder.Marshal(metadata, decoder.JSON, false)
	s.Require().NoError(err)

	key := s.seedUnfinishedBackup(storagePath, metadata.BackupID, metadata.Namespace)
	s.putObject(path.Join(storagePath, key, "metadata.json"), content)

	return key
}

// seedUnfinishedBackup writes one data file of a server backup of the routine to the bucket under
// storagePath, without the metadata a finished backup has. It returns the backup's key.
func (s *ServerBuildSuite) seedUnfinishedBackup(storagePath, jobID, namespace string) string {
	key := path.Join(routineName, jobID)
	s.putObject(path.Join(storagePath, key, "ns", namespace, "query-stream/data/p0/0.seg"), []byte("records"))

	return key
}

// putObject writes an object of s3Bucket.
func (s *ServerBuildSuite) putObject(key string, body []byte) {
	ctx := s.T().Context()
	_, err := s.s3RootClient(ctx, s.s3Endpoint).PutObject(ctx, &awsS3.PutObjectInput{
		Bucket: aws.String(s3Bucket),
		Key:    aws.String(key),
		Body:   bytes.NewReader(body),
	})
	s.Require().NoError(err)
}

// assertClusterConfiguration checks that GET /v1/retrieve/configuration returns the node's
// configuration file. The node uploads it after the backup is listed.
func (s *ServerBuildSuite) assertClusterConfiguration(e *env) {
	name, content := s.retrieveClusterConfiguration(e, serverJobTimeout)
	s.Equal(serverConf, content, "%s differs from the node's configuration file", name)
}

// assertNoClusterConfiguration checks that the server backup at key under storagePath holds no
// configuration file.
func (s *ServerBuildSuite) assertNoClusterConfiguration(storagePath, key string) {
	// The node writes udf.json and then its configuration file once the backup is listed.
	ok := s.eventually(serverJobTimeout, pollInterval, func() bool {
		return len(s.backupObjects(storagePath, key, "udf")) > 0
	})
	s.Require().True(ok, "backup %s has no udf.json", key)
	uploaded := s.eventually(3*time.Second, pollInterval, func() bool {
		return len(s.backupObjects(storagePath, key, "config")) > 0
	})
	s.False(uploaded, "backup %s holds a configuration file", key)
}

// startServerBuild starts a single-node cluster from image with the host files binds mounts, and
// connects a client to it.
func (s *ServerBuildSuite) startServerBuild(image string, binds []string) (dto.SeedNode, *as.Client) {
	ctx := s.T().Context()

	node, err := testcontainers.Run(ctx, image,
		testcontainers.WithExposedPorts(serverPort),
		testcontainers.WithHostConfigModifier(func(hostConfig *container.HostConfig) {
			hostConfig.Binds = append(hostConfig.Binds, binds...)
		}),
		testcontainers.WithFiles(
			testcontainers.ContainerFile{
				Reader:            strings.NewReader(serverConf),
				ContainerFilePath: "/etc/aerospike/aerospike.conf",
				FileMode:          0o644,
			},
			testcontainers.ContainerFile{
				Reader:            strings.NewReader(awsCredentials()),
				ContainerFilePath: "/root/.aws/credentials",
				FileMode:          0o600,
			},
		),
		testcontainers.WithEntrypoint("sh", "-c",
			"mkdir -p /opt/aerospike/data /opt/aerospike/smd /opt/aerospike/usr/udf/lua && "+
				"exec /usr/bin/asd --config-file /etc/aerospike/aerospike.conf --foreground "+
				"--preview backup-restore"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("service ready").WithStartupTimeout(serverStartTimeout)),
	)
	s.Require().NoError(err)
	s.terminateOnCleanup(node, "aerospike")

	host, err := node.Host(ctx)
	s.Require().NoError(err)

	port, err := node.MappedPort(ctx, serverPort)
	s.Require().NoError(err)

	seed := dto.SeedNode{HostName: host, Port: dto.Port(port.Num())}
	s.grantServerRoles(seed)

	client := s.waitForServerGrants(seed)
	s.T().Cleanup(client.Close)

	return seed, client
}

// grantServerRoles gives the admin superuser the roles the suite's own calls need, and creates
// serverBackupUser. The node accepts logins a moment after it reports ready.
func (s *ServerBuildSuite) grantServerRoles(seed dto.SeedNode) {
	var (
		admin *as.Client
		err   error
	)
	ok := s.eventually(serverStartTimeout, nodePollInterval, func() bool {
		admin, err = newServerClient(seed, adminUser, adminPassword)
		return err == nil
	})
	s.Require().True(ok, "admin login: %v", err)
	defer admin.Close()

	s.Require().NoError(admin.GrantRoles(nil, adminUser, serverAdminRoles))
	s.Require().NoError(admin.CreateUser(nil, serverBackupUser, serverBackupPassword, serverBackupRoles))
}

// waitForServerGrants polls until the roles grantServerRoles gave are in force, each user logging
// in afresh, and returns the admin client. The node applies role changes asynchronously.
func (s *ServerBuildSuite) waitForServerGrants(seed dto.SeedNode) *as.Client {
	var (
		admin *as.Client
		last  error
	)
	ok := s.eventually(grantTimeout, grantPollInterval, func() bool {
		if admin != nil {
			admin.Close()
		}
		admin, last = newServerClient(seed, adminUser, adminPassword)
		if last != nil {
			return false
		}
		last = serverGrantsInForce(seed, admin)

		return last == nil
	})
	s.Require().True(ok, "roles not in force after %s: %v", grantTimeout, last)

	return admin
}

// serverGrantsInForce checks, with commands that change nothing, that the admin client and a
// fresh login of serverBackupUser are refused none of the permissions their roles carry.
func serverGrantsInForce(seed dto.SeedNode, admin *as.Client) error {
	key, keyErr := as.NewKey(serverNamespace, setName, "grant-check")
	if keyErr != nil {
		return keyErr
	}
	if _, readErr := admin.Get(nil, key); readErr != nil && !readErr.Matches(types.KEY_NOT_FOUND_ERROR) {
		return fmt.Errorf("%s read: %w", adminUser, readErr)
	}

	backupUser, err := newServerClient(seed, serverBackupUser, serverBackupPassword)
	if err != nil {
		return fmt.Errorf("%s login: %w", serverBackupUser, err)
	}
	defer backupUser.Close()

	for user, client := range map[string]*as.Client{adminUser: admin, serverBackupUser: backupUser} {
		for _, command := range grantCheckCommands {
			response, err := requestInfo(client, command)
			if err != nil {
				return fmt.Errorf("%s %s: %w", user, command, err)
			}
			if strings.Contains(response, roleViolation) {
				return fmt.Errorf("%s %s: %s", user, command, response)
			}
		}
	}

	return nil
}

// newServerClient logs in to the node as user.
func newServerClient(seed dto.SeedNode, user, password string) (*as.Client, error) {
	policy := as.NewClientPolicy()
	policy.User = user
	policy.Password = password

	client, err := as.NewClientWithPolicy(policy, seed.HostName, int(seed.Port))
	if err != nil {
		return nil, err
	}
	client.DefaultInfoPolicy.Timeout = serverInfoTimeout

	return client, nil
}

// requestInfo sends an info command to a node of client's cluster.
func requestInfo(client *as.Client, command string) (string, error) {
	node, err := client.Cluster().GetRandomNode()
	if err != nil {
		return "", err
	}

	response, err := node.RequestInfo(client.DefaultInfoPolicy, command)
	if err != nil {
		return "", err
	}

	return response[command], nil
}

// waitForFinishedBackup waits until ABS reports the backup of backupType triggered last as
// succeeded, and returns the newest backup of that type listed. A server backup is listed as
// soon as the server commits its metadata.json, a few seconds before its job ends.
func (s *ServerBuildSuite) waitForFinishedBackup(e *env, backupType model.BackupType) dto.BackupDetails {
	previousSuccesses := e.successesBeforeTrigger[backupType]
	previousFailures := e.failuresBeforeTrigger[backupType]

	ok := s.eventually(serverJobTimeout, pollInterval, func() bool {
		s.Require().Equal(previousFailures, int(s.metricBackupEventCount(e, backupType, outcomeFailure)),
			"%s backup failed", backupType)

		return s.metricBackupSuccessEventCount(e, backupType) > previousSuccesses
	})
	s.Require().True(ok, "%s backup did not succeed within %s", backupType, serverJobTimeout)

	backups := s.getBackups(e, backupType)
	s.Require().NotEmpty(backups, "the %s backup succeeded but no %s backup is listed", backupType, backupType)

	return backups[len(backups)-1] // listings are sorted by creation time
}

// waitForLastBackup waits until ABS reports want as the routine's last backup of backupType.
// ABS reads it from storage after the backup succeeds, in the background, and the next
// incremental backup takes its lower bound from it.
func (s *ServerBuildSuite) waitForLastBackup(e *env, backupType model.BackupType, want time.Time) {
	var last *time.Time

	ok := s.eventually(serverJobTimeout, pollInterval, func() bool {
		state := s.routineState(e)

		last = state.LastFull
		if backupType == model.BackupTypeIncremental {
			last = state.LastIncremental
		}

		return last != nil && last.Equal(want)
	})
	s.Require().True(ok, "last %s backup is %v, want %s", backupType, last, want)
}

// assertProgressClimbs polls the running backup of backupType until it ends, and checks what the
// polls saw: a percentage that never fell and passed the server's base scan range (the first
// half), records done that never fell, the namespace's server job listed while it ran, a record
// rate, and no total. The server holds a job at 95%
// while it drains, so that is as far as a running backup shows. The records done stay at most
// maxDone and, once the polls saw the backup past 90%, are at least minDone.
func (s *ServerBuildSuite) assertProgressClimbs(e *env, backupType model.BackupType, minDone, maxDone uint64) {
	s.T().Helper()

	var percentage uint
	var done uint64
	var sawActiveJob, sawRate bool

	ok := s.eventually(serverJobTimeout, pollInterval, func() bool {
		running := getRunningJob(s.routineState(e), backupType)
		if running == nil { // not started yet, or ended: the metric tells which
			return s.metricBackupSuccessEventCount(e, backupType) > e.successesBeforeTrigger[backupType]
		}

		s.GreaterOrEqual(running.PercentageDone, percentage, "%s progress fell", backupType)
		s.LessOrEqual(running.PercentageDone, uint(99), "%s progress passed the cap", backupType)
		s.GreaterOrEqual(running.DoneRecords, done, "%s records done fell", backupType)
		s.LessOrEqual(running.DoneRecords, maxDone, "%s records done", backupType)
		s.Zero(running.TotalRecords, "a server backup reports a total record count")
		percentage, done = running.PercentageDone, running.DoneRecords
		sawActiveJob = sawActiveJob || s.listsActiveServerJob(running)
		s.Require().NotNil(running.Metrics, "a running server backup reports its throughput")
		sawRate = sawRate || running.Metrics.RecordsPerSecond > 0

		return false
	})
	s.Require().True(ok, "%s backup did not finish within %s", backupType, serverJobTimeout)
	s.Greater(percentage, uint(90), "%s progress stopped short of the end", backupType)
	s.GreaterOrEqual(done, minDone, "%s records done", backupType)
	s.True(sawActiveJob, "the running %s backup listed no server job that was still running", backupType)
	s.True(sawRate, "the running %s backup reported no record rate", backupType)
}

// listsActiveServerJob checks the server jobs a running backup of serverNamespace lists, and
// reports whether its one job has not ended yet. The list is empty until the job first reports.
func (s *ServerBuildSuite) listsActiveServerJob(running *dto.RunningJob) bool {
	if len(running.ServerJobs) == 0 {
		return false
	}

	s.Require().Len(running.ServerJobs, 1, "one server job per namespace")
	job := running.ServerJobs[0]
	s.NotEmpty(job.JobID)
	s.Equal(serverNamespace, job.Namespace)
	s.Equal(running.DoneRecords, job.RecordsBackedUp, "records done are the job's")

	return !serverJobEnded(job.State)
}

func getRunningJob(state dto.RoutineState, backupType model.BackupType) *dto.RunningJob {
	running := state.Full
	if backupType == model.BackupTypeIncremental {
		running = state.Incremental
	}
	return running
}

// assertServerBackupListed checks that the listing of backupType holds want unchanged.
func (s *ServerBuildSuite) assertServerBackupListed(e *env, backupType model.BackupType, want dto.BackupDetails) {
	s.T().Helper()

	for _, backup := range s.getBackups(e, backupType) {
		if backup.Key == want.Key {
			s.Equal(want, backup)
			return
		}
	}

	s.Failf("backup not listed", "%s backup %s is not listed", backupType, want.Key)
}

// backUp runs a backup of backupType of the routine and returns it, once ABS reports it as the
// routine's last one, which the next incremental backup builds on.
func (s *ServerBuildSuite) backUp(e *env, backupType model.BackupType) dto.BackupDetails {
	s.triggerBackup(e, backupType)
	backup := s.waitForFinishedBackup(e, backupType)
	s.waitForLastBackup(e, backupType, backup.Created)

	return backup
}

// setBackupConsistency changes the consistency of the routine's backup policy through the
// configuration API, so that the routine's next backups are made with it.
func (s *ServerBuildSuite) setBackupConsistency(e *env, consistency dto.BackupConsistency) {
	policyURL := e.baseURL + "/v1/config/policies/" + policyName

	status, body := s.do(e, http.MethodGet, policyURL, nil)
	s.Require().Equal(http.StatusOK, status, "read the policy: %s", body)

	var policy dto.BackupPolicy
	s.Require().NoError(decoder.Deserialize(&policy, bytes.NewReader(body), decoder.JSON))
	policy.Consistency = consistency

	updated, err := decoder.Marshal(policy, decoder.JSON, false)
	s.Require().NoError(err)

	status, body = s.do(e, http.MethodPut, policyURL, updated)
	s.Require().Equal(http.StatusOK, status, "update the policy: %s", body)
}

// restoreStrict restores the backup at key in strict mode via POST /v1/restore/full, and waits
// for the job to succeed.
func (s *ServerBuildSuite) restoreStrict(e *env, key string) dto.RestoreJobStatus {
	return s.restoreStrictWithPolicy(e, key, dto.BaseRestorePolicy{})
}

// restoreStrictWithPolicy is restoreStrict with the options of policy.
func (s *ServerBuildSuite) restoreStrictWithPolicy(
	e *env,
	key string,
	policy dto.BaseRestorePolicy,
) dto.RestoreJobStatus {
	policy.Mode = dto.RestoreModeStrict

	return s.clearing(func() dto.RestoreJobStatus {
		return s.restoreBackup(e, key, &dto.RestorePolicy{BaseRestorePolicy: policy})
	})
}

// clearing runs a strict restore and checks that it cleared the namespace: a record written just
// before it is gone. A restore that did nothing would leave that record, and the backed-up ones
// the namespace may still hold.
func (s *ServerBuildSuite) clearing(restore func() dto.RestoreJobStatus) dto.RestoreJobStatus {
	s.putRecord(straySet, as.BinMap{ageBin: 0})

	status := restore()
	s.Nil(s.recordBins(straySet, 0), "the strict restore kept a record the backup does not hold")

	return status
}

// fuzzyBackups makes the routine's backups fuzzy, which the server finishes without the strict
// backup's checkpoint wait. For tests whose subject is not the consistency.
func fuzzyBackups(c *dto.Config) {
	c.BackupPolicies[policyName].Consistency = dto.BackupConsistencyFuzzy
}

// restoreFuzzyIntoEmpty empties the namespace and restores the fuzzy backup at key in fuzzy mode,
// which keeps the records already there: after it, the namespace holds what the backup does.
func (s *ServerBuildSuite) restoreFuzzyIntoEmpty(e *env, key string) dto.RestoreJobStatus {
	s.emptyNamespace(serverNamespace)

	return s.restoreBackup(e, key,
		&dto.RestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: dto.RestoreModeFuzzy}})
}

// restoreBackup restores the backup at key with policy via POST /v1/restore/full, and waits for
// the job to succeed.
func (s *ServerBuildSuite) restoreBackup(e *env, key string, policy *dto.RestorePolicy) dto.RestoreJobStatus {
	return s.restoreWithin(e, e.baseURL+"/v1/restore/full", pathRestoreRequest(key, policy), serverJobTimeout)
}

// pathRestoreRequest is a request to restore the backup at key with policy.
func pathRestoreRequest(key string, policy *dto.RestorePolicy) dto.RestoreRequest {
	request := defaultRestoreRequest(key)
	request.Policy = policy

	return request
}

// restoreStrictToTime restores the routine's backups up to timestamp in strict mode via POST
// /v1/restore/timestamp, and waits for the job to succeed.
func (s *ServerBuildSuite) restoreStrictToTime(e *env, timestamp time.Time) dto.RestoreJobStatus {
	return s.clearing(func() dto.RestoreJobStatus {
		return s.restoreToTime(e, timestamp, dto.RestoreModeStrict)
	})
}

// restoreToTime restores the routine's backups up to timestamp with mode via POST
// /v1/restore/timestamp, and waits for the job to succeed.
func (s *ServerBuildSuite) restoreToTime(e *env, timestamp time.Time, mode dto.RestoreMode) dto.RestoreJobStatus {
	return s.restoreWithin(e, e.baseURL+"/v1/restore/timestamp", timestampRestoreRequest(timestamp, mode),
		serverJobTimeout)
}

// timestampRestoreRequest is a request to restore the routine's backups up to timestamp with mode.
func timestampRestoreRequest(timestamp time.Time, mode dto.RestoreMode) dto.RestoreTimestampRequest {
	return dto.RestoreTimestampRequest{
		DestinationClusterConfig: dto.DestinationClusterConfig{
			Name: clusterName,
		},
		Policy:  &dto.TimestampRestorePolicy{BaseRestorePolicy: dto.BaseRestorePolicy{Mode: mode}},
		Time:    timestamp.UnixMilli(),
		Routine: routineName,
	}
}

// putRecord writes bins under key 0 into set of serverNamespace.
func (s *ServerBuildSuite) putRecord(set string, bins as.BinMap) {
	asKey, err := as.NewKey(serverNamespace, set, 0)
	s.Require().NoError(err)
	s.Require().NoError(s.client.Put(as.NewWritePolicy(0, 0), asKey, bins))
}

// recordBins returns the bins of the record under key in set of serverNamespace, or nil when
// there is none.
func (s *ServerBuildSuite) recordBins(set string, key int) as.BinMap {
	asKey, err := as.NewKey(serverNamespace, set, key)
	s.Require().NoError(err)

	record, err := s.client.Get(nil, asKey)
	if errors.Is(err, as.ErrKeyNotFound) {
		return nil
	}
	s.Require().NoError(err)

	return record.Bins
}

// recordAges returns the age of the record under each of the keys 0 to keys-1 in setName of
// serverNamespace, by key. A key without a record is left out.
func (s *ServerBuildSuite) recordAges(keys int) map[int]int {
	ages := make(map[int]int)
	for key := range keys {
		if bins := s.recordBins(setName, key); bins != nil {
			ages[key], _ = bins[ageBin].(int)
		}
	}

	return ages
}

// deleteDurably deletes the record under key in setName of serverNamespace and leaves a
// tombstone, which a strict backup holds as a delete.
func (s *ServerBuildSuite) deleteDurably(key int) {
	asKey, err := as.NewKey(serverNamespace, setName, key)
	s.Require().NoError(err)

	policy := as.NewWritePolicy(0, 0)
	policy.DurableDelete = true

	_, err = s.client.Delete(policy, asKey)
	s.Require().NoError(err)
}

// emptyNamespace removes every record and tombstone of ns with a truncate, and then the truncate
// state, for which the server refuses a strict restore into ns. The undo waits for the truncate
// to end: sent earlier, it would cut the truncate short.
func (s *ServerBuildSuite) emptyNamespace(ns string) {
	s.Require().NoError(s.client.Truncate(nil, ns, "", nil))

	ok := s.eventually(serverJobTimeout, truncatePollInterval, func() bool {
		stats := ";" + s.info("namespace/"+ns) + ";"

		return strings.Contains(stats, ";truncating=false;") &&
			strings.Contains(stats, ";objects=0;") && strings.Contains(stats, ";tombstones=0;")
	})
	s.Require().True(ok, "namespace %s is not empty %s after a truncate", ns, serverJobTimeout)
	s.Require().Equal("ok", s.info("truncate-namespace-undo:namespace="+ns))
}

// info sends an info command to the node.
func (s *ServerBuildSuite) info(command string) string {
	response, err := requestInfo(s.client, command)
	s.Require().NoError(err)

	return response
}

// backupJobFields returns the fields of the backup-status row of the server backup jobID. The
// node keeps finished jobs.
func (s *ServerBuildSuite) backupJobFields(jobID string) map[string]string {
	rows := statusRows(s.info("backup-status:job-id=" + jobID))
	s.Require().Len(rows, 1, "backup-status of job %s", jobID)

	return rows[jobID]
}

// jobIDOf returns the server job id a backup key ends with: the key is the routine's folder, then
// the job id.
func jobIDOf(key string) string {
	_, jobID, _ := strings.Cut(key, "/")

	return jobID
}

// restoreJobIDs returns the ids of the restore jobs the node knows, finished ones included.
func (s *ServerBuildSuite) restoreJobIDs() map[string]bool {
	ids := make(map[string]bool)
	for id := range statusRows(s.info("restore-status")) {
		ids[id] = true
	}

	return ids
}

// newRestoreJobFields returns the fields of the one restore-status row whose job is not in
// before: the job of the restore run since before was read.
func (s *ServerBuildSuite) newRestoreJobFields(before map[string]bool) map[string]string {
	var found []map[string]string
	for id, fields := range statusRows(s.info("restore-status")) {
		if !before[id] {
			found = append(found, fields)
		}
	}
	s.Require().Len(found, 1, "new restore jobs")

	return found[0]
}

// statusRows parses a backup-status or restore-status response, one ';'-separated row per job of
// ':'-separated key=value fields, into the fields of each row by job id. Time fields hold ':' of
// their own, so they come out cut; no caller reads them.
func statusRows(response string) map[string]map[string]string {
	rows := make(map[string]map[string]string)
	for row := range strings.SplitSeq(response, ";") {
		fields := make(map[string]string)
		for field := range strings.SplitSeq(row, ":") {
			if key, value, ok := strings.Cut(field, "="); ok {
				fields[key] = value
			}
		}

		if id, ok := fields["job-id"]; ok {
			rows[id] = fields
		}
	}

	return rows
}

// registerUDF registers the Lua UDF name with content.
func (s *ServerBuildSuite) registerUDF(name, content string) {
	task, err := s.client.RegisterUDF(nil, []byte(content), name, as.LUA)
	s.Require().NoError(err)
	s.Require().NoError(<-task.OnComplete())
}

// removeUDF removes the UDF name.
func (s *ServerBuildSuite) removeUDF(name string) {
	task, err := s.client.RemoveUDF(nil, name)
	s.Require().NoError(err)
	s.Require().NoError(<-task.OnComplete())
}

// udfContent polls until the node has the UDF name, and returns its content.
func (s *ServerBuildSuite) udfContent(name string) string {
	command := "udf-get:filename=" + name

	var response string
	ok := s.eventually(serverInfoTimeout, pollInterval, func() bool {
		response = s.info(command)
		return strings.Contains(response, "content=")
	})
	s.Require().True(ok, "%s: %s", command, response)

	_, encoded, _ := strings.Cut(response, "content=")
	encoded, _, _ = strings.Cut(encoded, ";")
	content, err := base64.StdEncoding.DecodeString(encoded)
	s.Require().NoError(err)

	return string(content)
}

// indexes returns the info response describing the secondary indexes of serverNamespace.
func (s *ServerBuildSuite) indexes() string {
	return s.info("sindex-list:ns=" + serverNamespace)
}

// assertServerBackupDetails checks the fields a full server backup of serverNamespace reports
// from the server's metadata: it was created at or after createdAfter, is keyed by its routine and
// job id, is not incremental, and is stored uncompressed and unencrypted in the MinIO bucket.
func (s *ServerBuildSuite) assertServerBackupDetails(backup dto.BackupDetails, createdAfter time.Time) {
	s.T().Helper()

	routine, jobID, _ := strings.Cut(backup.Key, "/")
	s.Equal(routineName, routine, "key %q is not in the routine's folder", backup.Key)
	s.True(asinfo.IsJobID(jobID), "key %q does not end with a server job id", backup.Key)
	s.Equal(serverNamespace, backup.Namespace)

	// The job id holds whole seconds.
	s.False(backup.Created.Before(createdAfter.Truncate(time.Second)),
		"created %s before the backup was triggered at %s", backup.Created, createdAfter)
	s.Equal(backup.Created.UnixMilli(), backup.Timestamp)
	s.True(backup.Finished.After(backup.Created), "finished %s, created %s", backup.Finished, backup.Created)
	s.Equal(backup.Finished.UnixMilli(), backup.FinishedTimestamp)
	s.True(backup.From.IsZero(), "a full backup has no lower bound, got %s", backup.From)

	s.Require().NotNil(backup.Storage)
	s.Require().NotNil(backup.Storage.S3Storage)
	s.Equal(s3Bucket, backup.Storage.S3Storage.Bucket)
	s.Equal("NONE", backup.Compression)
	s.Equal("NONE", backup.Encryption)
}

// awsCredentials is a shared AWS credentials file holding the MinIO root user as s3Profile.
func awsCredentials() string {
	return fmt.Sprintf("[%s]\naws_access_key_id = %s\naws_secret_access_key = %s\n",
		s3Profile, minioRootUser, minioRootPassword)
}

// startSharedMinIO starts MinIO and returns its endpoint on this host's LAN address. The
// Aerospike node uploads to it from inside Docker and ABS lists it from the host, and both
// share the one endpoint in the storage configuration, so neither localhost nor
// host.docker.internal works for both.
func (s *ServerBuildSuite) startSharedMinIO() string {
	endpoint, err := url.Parse(s.startMinIO())
	s.Require().NoError(err)

	lanAddress, err := hostLANAddress(s.T().Context())
	s.Require().NoError(err)

	endpoint.Host = net.JoinHostPort(lanAddress, endpoint.Port())

	return endpoint.String()
}

// hostLANAddress returns the address this host routes outbound traffic from. Dialing UDP
// sends nothing: it only picks the route.
func hostLANAddress(ctx context.Context) (string, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "udp4", "192.0.2.1:9")
	if err != nil {
		return "", fmt.Errorf("failed to find the LAN address: %w", err)
	}
	defer func() { _ = conn.Close() }()

	return conn.LocalAddr().(*net.UDPAddr).IP.String(), nil
}

// assertCompleteJobs checks that jobs are the complete server jobs that wrote backups, one per
// namespace in the order of namespaces, each having backed up at least minRecords of its
// namespace.
// The server counts a record once per scan that reads it, and a strict backup's incremental scan
// reads again the records written shortly before the backup started: a count is not exact.
func (s *ServerBuildSuite) assertCompleteJobs(
	jobs []dto.ServerBackupJob,
	backups []dto.BackupDetails,
	namespaces []string,
	minRecords map[string]uint64,
) {
	s.T().Helper()

	keys := make(map[string]string, len(backups))
	for _, backup := range backups {
		keys[backup.Namespace] = jobIDOf(backup.Key)
	}

	s.Require().Len(jobs, len(namespaces), "server jobs")
	for i, namespace := range namespaces {
		job := jobs[i]
		s.Equal(namespace, job.Namespace)
		s.Equal(keys[namespace], job.JobID, "job of namespace %s wrote its backup", namespace)
		s.Equal("COMPLETE", job.State, "job of namespace %s", namespace)
		s.Empty(job.ErrorReason)
		s.Empty(job.AbortOrigin)
		s.GreaterOrEqual(job.RecordsBackedUp, minRecords[namespace], "records of namespace %s", namespace)
		s.Positive(job.BytesBackedUp, "bytes of namespace %s", namespace)
		s.Zero(job.RecordsReadFailed)
		s.Require().NotNil(job.StartTime)
		s.Require().NotNil(job.FinishTime)
		s.False(job.FinishTime.Before(*job.StartTime), "job of namespace %s finished before it started", namespace)
	}
}
