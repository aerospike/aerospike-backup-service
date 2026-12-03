//go:build integration

package integration

import (
	"fmt"
	"os"
	"path"
	"slices"
)

// envShard splits a run over processes started at the same time: "2/6" makes this process the
// second of six, and it skips the tests of the other shards. Each process starts its own
// containers, so the shards share nothing.
const envShard = "ABS_IT_SHARD"

// slowTests are the tests a run spends most of its time in, longest first. They are dealt apart
// from the others, so that the longest ones land in different shards. A test missing here is
// dealt with the others: the run is as complete, only less even.
var slowTests = []string{
	"TestServerRestoreOptions",
	"TestServerRestoreByTimestampWorkflow",
	"TestServerRestoreMixedChainByTimestamp",
	"TestServerProgress",
	"TestServerRestoreByTimestampIntoEmptyNamespace",
	"TestServerMultipleNamespaces",
	"TestServerRestoreByPath",
	"TestServerRestoreCancel",
	"TestServerRestoreFuzzyChainByTimestamp",
}

// shard is one of total shares of the tests.
type shard struct {
	index, total int
	// seen counts the tests met so far that are not slow: it tells whose turn the next one is.
	seen int
}

// ownShard is the share of the tests this process runs: all of them, unless envShard is set.
var ownShard = &shard{index: 1, total: 1}

// useShardFromEnv makes ownShard the shard envShard names. A value that names no shard is an
// error, since a process that takes no test would pass.
func useShardFromEnv() error {
	value := os.Getenv(envShard)
	if value == "" {
		return nil
	}

	var index, total int
	if _, err := fmt.Sscanf(value, "%d/%d", &index, &total); err != nil || index < 1 || index > total {
		return fmt.Errorf("%s=%q: want index/total, with index from 1 to total", envShard, value)
	}

	ownShard = &shard{index: index, total: total}

	return nil
}

// takes reports whether test is this shard's. Every process sees the same tests in the same
// order, so the shards agree on the deal without talking.
func (s *shard) takes(test string) bool {
	if position := slices.Index(slowTests, test); position >= 0 {
		return s.ofSlow(position) == s.index
	}

	turn := s.seen%s.total + 1
	s.seen++

	return turn == s.index
}

// ofSlow is the shard of the slow test at position. The deal goes over the shards and then
// back, so the shard with the longest test gets the shortest of the next round.
func (s *shard) ofSlow(position int) int {
	round, place := position/s.total, position%s.total
	if round%2 == 1 {
		return s.total - place
	}

	return place + 1
}

// skipOtherShards skips a test of another shard. Every SetupTest calls it first, so that such a
// test costs no setup.
func (s *Suite) skipOtherShards() {
	if !ownShard.takes(path.Base(s.T().Name())) {
		s.T().Skipf("runs in another shard: this is %d of %d", ownShard.index, ownShard.total)
	}
}
