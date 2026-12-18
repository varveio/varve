// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package usage

import "bytes"

// A range counts most folders light. Only a folder kept as a path needs a
// profile and a sample, and one of fewer objects than the folder minimum
// is kept only when registered, so a folder opens light unless it is
// registered or open at the range's first key: it counts only what its
// parent lists of it (childCounts), and its objects and the child folders
// it closed wait in its range's log. When it closes, the log is its
// parent's if the parent is light too; otherwise the parent counts it in
// full, once (closeLight). A light folder that reaches lightObjects, or
// FolderMinimum when lower, could be kept: it and every folder below it on
// the stack become heavy, each counting the part of the log that is its
// own (promote). Every object is so counted in full once, in the nearest
// heavy folder, and only the few folders of many objects are merged into
// their parents, profile and sample, as the keys leave them.
//
// The folders below a heavy one on the stack are heavy too, so the light
// ones are a run at the top, the first of them the stack's heavy, and the
// log holds the objects under that one and nothing else: at most
// lightObjects of them, with as many child folders and their keys.

// lightObjects is the most objects a range logs before it counts a folder
// in full: about 100 bytes each and its key. A test lowers it.
var lightObjects = 4096

// objectLog is the objects and closed child folders of a range's light
// folders, in the order met, with the keys of the objects and the classes
// of the folders.
type objectLog struct {
	objects  []loggedObject
	children []loggedChild
	keys     []byte
	classes  childClasses
}

// loggedObject is one object of a light folder: its key, at keys in the
// log, the depth of its folder on the stack, whether its key is that
// folder's own (self) and whether the registered path of its key owns it.
type loggedObject struct {
	object      figureObject
	start, end  int
	depth       int
	self, owned bool
}

// loggedChild is one child folder a light folder closed, at depth on the
// stack, its classes at start to end of the log's.
type loggedChild struct {
	path       string
	depth      int
	counts     childCounts
	start, end int
}

// add counts one object of a light folder, self when its key is the
// folder's own.
func (child *childCounts) add(object figureObject, self bool) {
	child.Measure.add(object.size)
	if object.marker {
		child.markers++
	}
	if object.dated {
		child.newest = newer(child.newest, child.dated, object.modified)
		child.dated++
	} else {
		child.undated++
	}
	child.classes.add(object.class, object.size)
	child.exact = child.exact || self
}

// logObject logs an object of the light folder at the top of the stack,
// and counts in full the folders that may now be kept.
func (worker *rangeWorker) logObject(key []byte, object figureObject, self, owned bool) error {
	top := len(worker.stack) - 1
	worker.stack[top].light.add(object, self)
	log := &worker.log
	start := len(log.keys)
	log.keys = append(log.keys, key...)
	log.objects = append(log.objects, loggedObject{object: object, start: start, end: len(log.keys), depth: top, self: self, owned: owned})

	limit := lightObjects
	if minimum := worker.request.FolderMinimum; minimum > 0 && minimum < int64(limit) {
		limit = int(minimum)
	}
	for worker.heavy < len(worker.stack) && len(log.objects) >= limit {
		if err := worker.promote(); err != nil {
			return err
		}
	}
	return nil
}

// promote counts in full the first light folder of the stack: the part of
// the log that is its own, before the folder open below it, leaves the log.
func (worker *rangeWorker) promote() error {
	at := worker.heavy
	folder, log := worker.stack[at], &worker.log
	objects, children := len(log.objects), len(log.children)
	if at+1 < len(worker.stack) {
		objects, children = worker.stack[at+1].logged, worker.stack[at+1].children
	}
	folder.heavy()
	if err := worker.replay(folder, at, log.objects[:objects], log.children[:children]); err != nil {
		return err
	}
	worker.heavy++
	log.drop(objects, children)
	for _, above := range worker.stack[at+1:] {
		above.logged -= objects
		above.children -= children
	}
	return nil
}

// closeLight closes folder, which is light, below parent: a light parent
// lists it from its log, and a heavy one counts every logged object in
// full, its own, and lists it.
func (worker *rangeWorker) closeLight(folder, parent *folderState) error {
	log := &worker.log
	depth := len(worker.stack)
	if depth > worker.heavy {
		start := len(log.classes)
		log.classes = append(log.classes, folder.light.classes...)
		counts := folder.light
		counts.classes = nil
		log.children = append(log.children, loggedChild{path: folder.path, depth: depth, counts: counts, start: start, end: len(log.classes)})
		exact := parent.light.exact
		parent.light.merge(folder.light, nil)
		parent.light.exact = exact
		return nil
	}
	// Every logged object is folder's, and none is parent's directly.
	if err := worker.replay(parent, depth-1, log.objects, nil); err != nil {
		return err
	}
	parent.subtree.children.addWhole(folder.path[len(parent.path):], folder.light, nil)
	log.drop(len(log.objects), len(log.children))
	return nil
}

// replay counts in full in folder, at depth on the stack, logged objects
// of its subtree, and the child folders it closed among children.
func (worker *rangeWorker) replay(folder *folderState, depth int, objects []loggedObject, children []loggedChild) error {
	log := &worker.log
	counts := &folder.subtree
	for i := range objects {
		logged := &objects[i]
		key := log.keys[logged.start:logged.end]
		worker.scratch = appendLower(worker.scratch[:0], fileType(key[bytes.LastIndexByte(key, '/')+1:]))
		counts.add(worker.scratch, logged.object)
		if logged.depth == depth {
			counts.direct.add(logged.object.size)
			counts.directClasses.add(logged.object.class, logged.object.size)
			if logged.self {
				counts.exactKey, counts.self = true, logged.object
			}
		}
		if logged.owned {
			continue
		}
		folder.own.add(logged.object)
		if err := worker.sampleAdd(&folder.sample, key, logged.object.size); err != nil {
			return err
		}
	}
	for _, child := range children {
		if child.depth == depth+1 {
			whole := child.counts
			whole.classes = log.classes[child.start:child.end]
			counts.children.addWhole(child.path[len(folder.path):], whole, nil)
		}
	}
	return nil
}

// drop takes the first objects and children out of the log, with their
// keys and classes.
func (log *objectLog) drop(objects, children int) {
	keys := len(log.keys)
	if objects < len(log.objects) {
		keys = log.objects[objects].start
	}
	kept := copy(log.objects, log.objects[objects:])
	log.objects = log.objects[:kept]
	for i := range log.objects {
		log.objects[i].start -= keys
		log.objects[i].end -= keys
	}
	log.keys = log.keys[:copy(log.keys, log.keys[keys:])]

	classes := len(log.classes)
	if children < len(log.children) {
		classes = log.children[children].start
	}
	kept = copy(log.children, log.children[children:])
	clear(log.children[kept:])
	log.children = log.children[:kept]
	for i := range log.children {
		log.children[i].start -= classes
		log.children[i].end -= classes
	}
	log.classes = log.classes[:copy(log.classes, log.classes[classes:])]
}
