//go:build integration

package integration

import (
	"fmt"
	"os"
)

// envShard splits a run over processes started at the same time: "2/6" makes this process the
// second of six. The tests go round the shards in the order they run, and a process skips those
// of the other shards. Each process starts its own containers, so the shards share nothing.
const envShard = "ABS_IT_SHARD"

// shard is one of total equal shares of the tests.
type shard struct {
	index, total int
	// seen counts the tests met so far: it tells whose turn the next one is.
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

// takesNext reports whether the next test is this shard's, and counts it.
func (s *shard) takesNext() bool {
	turn := s.seen%s.total + 1
	s.seen++

	return turn == s.index
}

// BeforeTest skips a test of another shard.
func (s *Suite) BeforeTest(_, _ string) {
	if !ownShard.takesNext() {
		s.T().Skipf("runs in another shard: this is %d of %d", ownShard.index, ownShard.total)
	}
}
