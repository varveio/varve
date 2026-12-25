// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package dropoff

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"

	"github.com/varveio/varve/internal/localfs"
)

var errReceiving = unavailable("the server is receiving other files; send this one again in a moment")

// turn is an advisory-locked slot for receiving a file or running a commit.
// Exiting processes release their locks automatically.
type turn struct {
	top  *localfs.Folder
	name string
	held *os.File
}

func turnName(number int) string       { return fmt.Sprintf("receiving-%d", number) }
func commitTurnName(number int) string { return fmt.Sprintf("committing-%d", number) }

func partOf(turn string) string   { return turn + ".part" }
func targetOf(turn string) string { return turn + ".target" }
func bytesOf(turn string) string  { return turn + ".bytes" }

func (drops *DropOffs) turnNames() []string {
	var names []string
	for number := range drops.limits.Receiving {
		names = append(names, turnName(number+1))
	}
	for number := range drops.limits.Committing {
		names = append(names, commitTurnName(number+1))
	}
	return names
}

func (turn turn) clear() error {
	return errors.Join(removeIfThere(turn.top, partOf(turn.name)), removeIfThere(turn.top, targetOf(turn.name)), removeIfThere(turn.top, bytesOf(turn.name)))
}

// recover cleans up state left by a process that crashed while holding turn.
// If it wrote target, its drop-off's cached usage is invalidated so files are
// recounted on next read.
func (turn turn) recover() error {
	target, err := readTarget(turn.top, turn.name)
	if err != nil {
		return err
	}
	if place, _, found := cutPlace(target); found {
		opened, err := openPlace(turn.top, place)
		if err == nil {
			err = errors.Join(removeIfThere(opened, usedName), opened.Close())
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return turn.clear()
}

func (turn turn) release() error {
	return errors.Join(turn.clear(), release(turn.held))
}

func readTarget(top *localfs.Folder, turn string) (string, error) {
	target, err := read(top, targetOf(turn))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(target), err
}

func cutPlace(target string) (place, file string, found bool) {
	parts := strings.SplitN(target, "/", 3)
	if len(parts) < 3 {
		return "", "", false
	}
	return parts[0] + "/" + parts[1], parts[2], true
}

// tryTurn acquires the named turn if free and recovers any leftover state.
func tryTurn(top *localfs.Folder, name string) (turn, bool, error) {
	file, err := openLock(top, name+".lock")
	if err != nil {
		return turn{}, false, err
	}
	free, err := localfs.TryLock(file, true)
	if err != nil || !free {
		return turn{}, false, errors.Join(err, file.Close())
	}
	taken := turn{top: top, name: name, held: file}
	if err := taken.recover(); err != nil {
		return turn{}, false, errors.Join(err, release(file))
	}
	return taken, true, nil
}

// takeTurn acquires a free receiving turn for target (STORAGE-ID/NAME/FILE, or
// "" for an archive). It refuses duplicate concurrent targets and busy slots.
func (drops *DropOffs) takeTurn(top *localfs.Folder, target string) (taken turn, err error) {
	var mine *turn
	defer func() {
		if err != nil && mine != nil {
			err = errors.Join(err, mine.release())
		}
	}()
	for number := range drops.limits.Receiving {
		next, free, err := tryTurn(top, turnName(number+1))
		switch {
		case err != nil:
			return turn{}, err
		case free && mine == nil:
			mine = &next
		case free:
			_ = release(next.held)
		case target != "":
			receiving, err := readTarget(top, turnName(number+1))
			if err != nil {
				return turn{}, err
			}
			if receiving == target {
				return turn{}, unavailable("the server is receiving a file of that name for this drop-off; send this one again later")
			}
		}
	}
	if mine == nil {
		return turn{}, errReceiving
	}
	if target != "" {
		// Written before any upload bytes so recover invalidates used on crash.
		if err := create(top, targetOf(mine.name), []byte(target)); err != nil {
			return turn{}, notStored(err)
		}
	}
	return *mine, nil
}

func (drops *DropOffs) takeCommitTurn(top *localfs.Folder) (turn, error) {
	for number := range drops.limits.Committing {
		taken, free, err := tryTurn(top, commitTurnName(number+1))
		if err != nil || free {
			return taken, err
		}
	}
	return turn{}, errCommitting
}

// copies records the byte reservation held by this commit turn.
func (turn turn) copies(size int64) error {
	if err := removeIfThere(turn.top, bytesOf(turn.name)); err != nil {
		return err
	}
	if err := create(turn.top, bytesOf(turn.name), strconv.AppendInt(nil, size, 10)); err != nil {
		return notStored(err)
	}
	return nil
}

func (drops *DropOffs) copying(top *localfs.Folder, mine string) (int64, error) {
	var total int64
	for number := range drops.limits.Committing {
		name := commitTurnName(number + 1)
		if name == mine {
			continue
		}
		content, err := read(top, bytesOf(name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		size, err := strconv.ParseInt(string(content), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("read what a commit copies: %w", err)
		}
		total += size
	}
	return total, nil
}

// holds returns total bytes reserved across stored uploads, in-flight uploads,
// and commit copies, excluding turn mine.
func (drops *DropOffs) holds(top *localfs.Folder, mine string) (int64, error) {
	kept, err := held(top)
	if err != nil {
		return 0, err
	}
	arriving, _, err := drops.arriving(top, mine, "")
	if err != nil {
		return 0, err
	}
	copying, err := drops.copying(top, mine)
	return kept + arriving + copying, err
}

// arriving returns total reserved bytes across other receiving turns and the
// subset destined for drop-off place.
func (drops *DropOffs) arriving(top *localfs.Folder, mine, place string) (all, ofPlace int64, err error) {
	for number := range drops.limits.Receiving {
		name := turnName(number + 1)
		if name == mine {
			continue
		}
		part, err := top.Look(partOf(name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, 0, err
		}
		target, err := readTarget(top, name)
		if err != nil {
			return 0, 0, err
		}
		all += part.Size()
		if other, _, _ := cutPlace(target); other == place {
			ofPlace += part.Size()
		}
	}
	return all, ofPlace, nil
}

// TakeTurn acquires a receiving slot for an archive upload outside any
// drop-off. Call release when finished. Returns UNAVAILABLE if all slots are
// busy.
func (drops *DropOffs) TakeTurn(ctx context.Context) (release func(), err error) {
	return drops.holdTurn(ctx, func(top *localfs.Folder) (turn, error) { return drops.takeTurn(top, "") })
}

// CommitTurn acquires a commit slot, implementing storage.DropOffs.
func (drops *DropOffs) CommitTurn(ctx context.Context) (release func(), err error) {
	return drops.holdTurn(ctx, drops.takeCommitTurn)
}

func (drops *DropOffs) holdTurn(ctx context.Context, take func(top *localfs.Folder) (turn, error)) (release func(), err error) {
	top, err := drops.open(true)
	if err != nil {
		return nil, err
	}
	taken, err := func() (turn, error) {
		unlock, err := drops.lock(ctx, top)
		if err != nil {
			return turn{}, err
		}
		defer unlock()
		return take(top)
	}()
	if err != nil {
		return nil, errors.Join(err, top.Close())
	}
	return func() { _ = errors.Join(taken.release(), top.Close()) }, nil
}
