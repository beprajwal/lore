package lore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const maxAgentRangeBytes int64 = 64 << 20

type agentCheckpoint struct {
	RangeStart int64  `json:"rangeStart,omitempty"`
	RawHash    string `json:"rawHash,omitempty"`
	PrefixSize int64  `json:"prefixSize,omitempty"`
	PrefixHash string `json:"prefixHash,omitempty"`
	Offset     int64  `json:"offset"`
	Inode      uint64 `json:"inode"`
	JobID      string `json:"jobId"`
}

func completedAgentEnd(file *os.File, size int64) (int64, error) {
	if size == 0 {
		return 0, nil
	}
	start := size - (8 << 20)
	if start < 0 {
		start = 0
	}
	tail := make([]byte, size-start)
	if _, err := file.ReadAt(tail, start); err != nil {
		return 0, err
	}
	index := bytes.LastIndexByte(tail, '\n')
	if index < 0 {
		if start == 0 {
			return 0, nil
		}
		return 0, errors.New("native transcript has no completed line in bounded tail")
	}
	return start + int64(index) + 1, nil
}
func enqueueAgentRange(ctx context.Context, home string, options AgentHookOptions, cwd, transcript string) (AgentHookResult, error) {
	var result AgentHookResult
	canonical, err := filepath.EvalSymlinks(transcript)
	if err != nil {
		return result, errors.New("native transcript is unavailable")
	}
	file, err := os.Open(canonical)
	if err != nil {
		return result, errors.New("native transcript is unavailable")
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return result, err
	}
	if !stat.Mode().IsRegular() {
		return result, errors.New("invalid or oversized native transcript")
	}
	end, err := completedAgentEnd(file, stat.Size())
	if err != nil {
		return result, err
	}
	key := Hash(options.Agent + "\n" + canonical + "\n" + options.Workspace + "\n" + options.Project)
	path, err := safeKnowledgePath(home, "operations/agents/"+key+".json")
	if err != nil {
		return result, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return result, err
	}
	lockPath, err := safeKnowledgePath(home, "operations/agents/"+key+".json.lock")
	if err != nil {
		return result, err
	}
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return result, err
	}
	defer lock.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			return result, err
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	var previous agentCheckpoint
	data, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(data, &previous) != nil {
			return result, errors.New("invalid agent offset checkpoint")
		}
	} else if !os.IsNotExist(err) {
		return result, err
	}
	inode := uint64(0)
	if native, ok := stat.Sys().(*syscall.Stat_t); ok {
		inode = native.Ino
	}
	if previous.Offset < 0 || previous.RangeStart < 0 || previous.RangeStart > previous.Offset || previous.PrefixSize < 0 || previous.PrefixSize > 1<<20 {
		return result, errors.New("invalid agent offset checkpoint")
	}
	from := previous.Offset
	if from > end || previous.Inode != inode {
		from = 0
	}
	if from > 0 && previous.RawHash != "" {
		digest, e := agentRawHash(file, previous.RangeStart, previous.Offset)
		if e != nil || digest != previous.RawHash {
			from = 0
		}
	}
	if from > 0 && previous.PrefixHash != "" {
		digest, e := agentRawHash(file, 0, previous.PrefixSize)
		if e != nil || digest != previous.PrefixHash {
			from = 0
		}
	}
	if end <= from {
		result.Skipped = true
		result.JobID = previous.JobID
		return result, nil
	}
	if end-from > maxAgentRangeBytes {
		return result, errors.New("new native transcript range exceeds 64 MiB; cursor unchanged")
	}
	rawHash, err := agentRawHash(file, from, end)
	if err != nil {
		return result, err
	}
	prefixSize := end
	if prefixSize > 1<<20 {
		prefixSize = 1 << 20
	}
	prefixHash, err := agentRawHash(file, 0, prefixSize)
	if err != nil {
		return result, err
	}
	exe := options.Executable
	if exe == "" {
		exe, err = os.Executable()
		if err != nil {
			return result, err
		}
	}
	argv := []string{exe, "--home", home, "agent", "read", "--agent", options.Agent, "--cwd", cwd, "--from-offset", strconv.FormatInt(from, 10), "--to-offset", strconv.FormatInt(end, 10), "--expected-inode", strconv.FormatUint(inode, 10), "--raw-hash", rawHash}
	for _, root := range options.AllowedRoots {
		argv = append(argv, "--root", root)
	}
	runtime, err := NewRuntime(home)
	if err != nil {
		return result, err
	}
	defer runtime.Close()
	// Revision identifies this observation; source resolution still hashes actual
	// projected content. No timestamp is asserted as a decision's effective date.
	revision := fmt.Sprintf("native:%d:%d:%d:%s", inode, from, end, rawHash)
	job, err := runtime.Enqueue(CaptureRequest{Workspace: options.Workspace, Project: options.Project, Source: SourceInput{Kind: "session", Resource: canonical, Retention: "reference", Revision: revision, Reader: argv}})
	if err != nil {
		return result, err
	}
	next, _ := json.Marshal(agentCheckpoint{Offset: end, Inode: inode, JobID: job.ID, RangeStart: from, RawHash: rawHash, PrefixSize: prefixSize, PrefixHash: prefixHash})
	// Queue commit precedes cursor commit. A crash between the two repeats the
	// same durable enqueue rather than losing a conversation range.
	if err = atomicKnowledge(path, next); err != nil {
		return result, err
	}
	result.JobID = job.ID
	return result, nil
}

func agentRawHash(file *os.File, from, to int64) (string, error) {
	if from < 0 || to < from || to-from > maxAgentRangeBytes {
		return "", errors.New("invalid native hash range")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(file, from, to-from))
	if err != nil {
		return "", err
	}
	if n != to-from {
		return "", errors.New("native transcript range is unavailable")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
