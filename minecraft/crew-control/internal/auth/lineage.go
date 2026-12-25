package auth

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
)

var (
	ErrListChanged    = errors.New("the passkeys that would go are not the ones shown")
	ErrLastPasskey    = errors.New("that would leave no passkey that can sign in")
	ErrActorGone      = errors.New("the passkey asking for the removal is gone")
	ErrInviterGone    = errors.New("the passkey that made the invite is gone")
	errLineageUnknown = errors.New("who invited whom cannot be read")
)

// ancestor is what is remembered of every passkey ever enrolled, removed or
// not. It is kept apart from passkeys.json so that the chain from a stolen
// passkey survives a removed link, and code that rewrites passkeys.json
// without knowing about invites.
type ancestor struct {
	Operator  string `json:"operator"`
	InvitedBy string `json:"invitedBy,omitempty"`
}

type lineage map[string]ancestor

// note records a passkey, never losing an inviter already known.
func (l lineage) note(name, op, invitedBy string) (changed bool) {
	a, ok := l[name]
	if ok && (a.InvitedBy != "" || invitedBy == "") {
		return false
	}
	l[name] = ancestor{Operator: op, InvitedBy: invitedBy}
	return true
}

// readLineage goes to disk each time, so a file repaired by hand counts at
// once. A missing file is an empty history; a damaged one is an error, since
// writing over it would lose what it held.
func (p *Passkeys) readLineage() (lineage, error) {
	raw, err := os.ReadFile(p.lineagePath)
	if errors.Is(err, os.ErrNotExist) {
		return lineage{}, nil
	}
	l := lineage{}
	if err == nil {
		err = json.Unmarshal(raw, &l)
	}
	// A file holding null unmarshals into no map at all.
	if err == nil && l == nil {
		err = errors.New("holds no record")
	}
	if err != nil {
		return lineage{}, errors.Join(errLineageUnknown, err)
	}
	return l, nil
}

func (p *Passkeys) writeLineage(l lineage) error {
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	return writeAtomic(p.lineagePath, raw)
}

// recall merges the file's entries with the history, in both directions: an
// entry that lost its inviter gets it back. Called with the lock held.
func (p *Passkeys) recall() {
	l, err := p.readLineage()
	changed := false
	for name, k := range p.byKey {
		changed = l.note(name, k.Operator, k.InvitedBy) || changed
		if k.InvitedBy == "" {
			k.InvitedBy = l[name].InvitedBy
		}
	}
	if err == nil && changed {
		err = p.writeLineage(l)
	}
	if err != nil && p.onLineage != nil {
		p.onLineage(err)
	}
}

// descendants is every passkey still held that goes when target does: itself,
// and all enrolled from it directly or through others, removed or not.
func (p *Passkeys) descendants(l lineage, target string) []string {
	children := map[string][]string{}
	for name, a := range l {
		children[a.InvitedBy] = append(children[a.InvitedBy], name)
	}
	for name, k := range p.byKey {
		if k.InvitedBy != "" && l[name].InvitedBy != k.InvitedBy {
			children[k.InvitedBy] = append(children[k.InvitedBy], name)
		}
	}
	seen, queue, held := map[string]bool{target: true}, []string{target}, []string{}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if _, ok := p.byKey[name]; ok {
			held = append(held, name)
		}
		for _, c := range children[name] {
			if !seen[c] {
				seen[c] = true
				queue = append(queue, c)
			}
		}
	}
	slices.Sort(held)
	return held
}

// leavesNone is whether removing set would leave nobody able to sign in with
// a passkey; one of an operator no longer listed does not count.
func (p *Passkeys) leavesNone(set []string, listed func(string) bool) bool {
	for name, k := range p.byKey {
		if listed(k.Operator) && !slices.Contains(set, name) {
			return false
		}
	}
	return true
}

// removal is one question put to the store: what goes with target, asked by
// the passkey actor ("" for a sign-in that has none), who was shown expect.
type removal struct {
	target, actor string
	expect        []string
	listed        func(string) bool
	// live is asked last; nil when there is no request behind the removal.
	live func() bool
}

// plan judges a removal against the store as it is now. Called with the lock
// held.
func (p *Passkeys) plan(q removal) (lineage, []string, error) {
	if err := p.sync(); err != nil {
		return nil, nil, err
	}
	if _, ok := p.byKey[q.actor]; q.actor != "" && !ok {
		return nil, nil, ErrActorGone
	}
	if _, ok := p.byKey[q.target]; !ok {
		return nil, nil, ErrUnknownKey
	}
	// Without the history the set could silently be short.
	l, err := p.readLineage()
	if err != nil {
		return nil, nil, err
	}
	set := p.descendants(l, q.target)
	expect := slices.Clone(q.expect)
	slices.Sort(expect)
	if !slices.Equal(set, expect) {
		return nil, nil, ErrListChanged
	}
	if p.leavesNone(set, q.listed) {
		return nil, nil, ErrLastPasskey
	}
	return l, set, nil
}

func (p *Passkeys) CanRemove(q removal) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, _, err := p.plan(q)
	return err
}

// Remove takes the whole set out in one write, so a crash or a failed write
// leaves all of it or none of it. bare names the operators it left with no
// passkey.
func (p *Passkeys) Remove(q removal) (set, bare []string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l, set, err := p.plan(q)
	if err != nil {
		return nil, nil, err
	}
	if q.live != nil && !q.live() {
		return nil, nil, ErrActorGone
	}
	// The history goes first: once an entry is gone, this is the only place
	// that says who it invited.
	for name, k := range p.byKey {
		l.note(name, k.Operator, k.InvitedBy)
	}
	if err := p.writeLineage(l); err != nil {
		return nil, nil, err
	}
	before := p.byKey
	p.byKey = map[string]*Passkey{}
	for name, k := range before {
		if !slices.Contains(set, name) {
			p.byKey[name] = k
		}
	}
	if err := p.save(); err != nil {
		p.byKey = before
		return nil, nil, err
	}
	p.handles = map[string][]byte{}
	for _, k := range p.byKey {
		p.handles[k.Operator] = k.UserHandle
	}
	for _, name := range set {
		op := before[name].Operator
		if _, held := p.handles[op]; !held && !slices.Contains(bare, op) {
			bare = append(bare, op)
		}
	}
	return set, bare, nil
}

// listedKey is one passkey as the operator page needs it.
type listedKey struct {
	Passkey
	Name string
	// Inviter is what is known of InvitedBy; InviterHeld is false once it has
	// been removed.
	Inviter     ancestor
	InviterHeld bool
	Removes     []string
	LeavesNone  bool
}

// Inventory lists every passkey with what removing it would take along. ok is
// false when the history cannot be read and those sets cannot be trusted.
func (p *Passkeys) Inventory(listed func(string) bool) (out []listedKey, ok bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.sync(); err != nil {
		return nil, false, err
	}
	l, lerr := p.readLineage()
	for name, k := range p.byKey {
		e := listedKey{Passkey: *k, Name: name}
		if k.InvitedBy != "" {
			e.Inviter = l[k.InvitedBy]
			if held, is := p.byKey[k.InvitedBy]; is {
				e.InviterHeld, e.Inviter.Operator = true, held.Operator
			}
		}
		if lerr == nil {
			e.Removes = p.descendants(l, name)
			e.LeavesNone = p.leavesNone(e.Removes, listed)
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b listedKey) int { return a.Created.Compare(b.Created) })
	return out, lerr == nil, nil
}
