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

// errReceiving refuses a file while as many are received as may be.
var errReceiving = unavailable("the server is receiving other files; send this one again in a moment")

// turn is one of the limits.receiving turns to receive a file, or of the
// limits.committing to commit a listing, held by its lock file. A process that ends gives its turns back.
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

// turnNames are the names of all turns.
func (drops *DropOffs) turnNames() []string {
	var names []string
	for number := range drops.limits.receiving {
		names = append(names, turnName(number+1))
	}
	for number := range drops.limits.committing {
		names = append(names, commitTurnName(number+1))
	}
	return names
}

// clear removes what the turn's holder received and did not keep, or gives
// back the bytes its copy takes.
func (turn turn) clear() error {
	return errors.Join(removeIfThere(turn.top, partOf(turn.name)), removeIfThere(turn.top, targetOf(turn.name)), removeIfThere(turn.top, bytesOf(turn.name)))
}

// recover clears the turn after a holder that stopped. That one can have
// stopped between keeping its file and counting it, so the files of its
// drop-off are counted again. It is called under the folder's lock.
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

// release clears the turn and gives it back.
func (turn turn) release() error {
	return errors.Join(turn.clear(), release(turn.held))
}

// readTarget is what the turn's holder receives, or "".
func readTarget(top *localfs.Folder, turn string) (string, error) {
	target, err := read(top, targetOf(turn))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(target), err
}

// cutPlace cuts the target of a turn after the name of its drop-off.
func cutPlace(target string) (place, file string, found bool) {
	parts := strings.SplitN(target, "/", 3)
	if len(parts) < 3 {
		return "", "", false
	}
	return parts[0] + "/" + parts[1], parts[2], true
}

// tryTurn takes the turn name when it is free, and clears it. It is
// called under the folder's lock.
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

// takeTurn takes a free turn for target, the file it receives as
// STORAGE-ID/NAME/FILE, or "" for a file of no drop-off. It refuses the target of
// another turn, and any when none is free. It is called under the folder's
// lock.
func (drops *DropOffs) takeTurn(top *localfs.Folder, target string) (taken turn, err error) {
	var mine *turn
	defer func() {
		if err != nil && mine != nil {
			err = errors.Join(err, mine.release())
		}
	}()
	for number := range drops.limits.receiving {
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
		// It has to be there when this process stops, for recover, and is
		// synced before what is kept.
		if err := errors.Join(create(top, targetOf(mine.name), []byte(target)), top.Sync()); err != nil {
			return turn{}, notStored(err)
		}
	}
	return *mine, nil
}

// takeCommitTurn takes a free turn for a commit, or refuses it. It is called
// under the folder's lock.
func (drops *DropOffs) takeCommitTurn(top *localfs.Folder) (turn, error) {
	for number := range drops.limits.committing {
		taken, free, err := tryTurn(top, commitTurnName(number+1))
		if err != nil || free {
			return taken, err
		}
	}
	return turn{}, errCommitting
}

// copies says that the copy of the commit that holds the turn takes size
// bytes. It is called under the folder's lock.
func (turn turn) copies(size int64) error {
	if err := removeIfThere(turn.top, bytesOf(turn.name)); err != nil {
		return err
	}
	if err := create(turn.top, bytesOf(turn.name), strconv.AppendInt(nil, size, 10)); err != nil {
		return notStored(err)
	}
	return nil
}

// copying is how many bytes the copies of other commits than mine take. It is
// called under the folder's lock.
func (drops *DropOffs) copying(top *localfs.Folder, mine string) (int64, error) {
	var total int64
	for number := range drops.limits.committing {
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

// holds is how many bytes the server holds for all drop-offs but those of the
// turn mine: files kept, files that arrive and copies. It is called under the
// folder's lock.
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

// arriving is how many bytes are reserved for the files that other turns
// than mine receive, and how many of those for the drop-off place. It is
// called under the folder's lock.
func (drops *DropOffs) arriving(top *localfs.Folder, mine, place string) (all, ofPlace int64, err error) {
	for number := range drops.limits.receiving {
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

// TakeTurn takes one of the turns in which files are received, for a
// file that is no drop-off's but counts among them. The caller calls
// release once the file is received. With none free it is UNAVAILABLE.
func (drops *DropOffs) TakeTurn(ctx context.Context) (release func(), err error) {
	return drops.holdTurn(ctx, func(top *localfs.Folder) (turn, error) { return drops.takeTurn(top, "") })
}

// CommitTurn takes one of the turns in which commits run, for a commit that
// opens no drop-off, as storage.DropOffs says.
func (drops *DropOffs) CommitTurn(ctx context.Context) (release func(), err error) {
	return drops.holdTurn(ctx, drops.takeCommitTurn)
}

// holdTurn holds the turn that take takes under the folder's lock, until
// release.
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
