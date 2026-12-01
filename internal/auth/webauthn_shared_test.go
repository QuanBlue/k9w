package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// Every ceremony can begin on one replica and finish on the other.
func TestSharedPasskeyAcrossReplicas(t *testing.T) {
	r := newReplicas(t, nil)
	k := r.a.passkeyUser("ann", []string{"k9w:viewer"})
	br := r.a.browser()
	ok(t, br.login("ann", testPassword))

	// Sign-in.
	o := parseOptions(t, br.on(r.a).post(pathLoginBegin, `{}`))
	cred := k.assert(o)
	pending := br.cookie
	ok(t, br.on(r.b).post(pathLoginFinish, assertionBody(cred)))
	ok(t, firstOf(br.me()))
	// Spent: neither replica takes it again.
	for _, h := range []*harness{r.a, r.b} {
		replay := h.browser()
		replay.cookie = pending
		expect(t, replay.post(pathLoginFinish, assertionBody(cred)), 401, "challenge_expired")
	}

	// Step-up, begun on B and finished on A.
	r.a.clock.Advance(StepUpWindow)
	ok(t, firstOf(br.on(r.a).me()))
	o = parseOptions(t, br.on(r.b).post(pathStepUpBegin, `{}`))
	ok(t, br.on(r.a).post(pathStepUpFinish, assertionBody(k.assert(o))))
	ok(t, firstOf(br.me()))

	// Registration of a second passkey.
	second := newSoftKey(t)
	o = parseOptions(t, br.on(r.a).post(pathRegisterBegin, `{}`))
	ok(t, br.on(r.b).post(pathRegisterFinish, registerBody("second", second.attest(o), "")))
	if n := len(r.a.user("ann").Passkeys); n != 2 {
		t.Fatalf("%d passkeys", n)
	}

	// The Secret holds neither the session, the account nor the challenge in
	// the clear.
	br2 := r.a.browser()
	ok(t, br2.login("ann", testPassword))
	o = parseOptions(t, br2.post(pathLoginBegin, `{}`))
	snap, err := r.challenges.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw := string(snap.Data[challengesKey])
	p, _ := r.a.svc.codec.open(br2.cookie)
	for _, secret := range []string{p.SID, "ann", o.PublicKey.Challenge} {
		if secret == "" || strings.Contains(raw, `"`+secret) {
			t.Fatalf("%q in the stored challenges: %s", secret, raw)
		}
	}
}

// A challenge put back by someone who can write the store, or moved to another
// session, is not answered.
func TestSharedChallengeCannotBePutBack(t *testing.T) {
	r := newReplicas(t, nil)
	k := r.a.passkeyUser("ann", []string{"k9w:viewer"})
	one, two := r.a.browser(), r.a.browser()
	ok(t, one.login("ann", testPassword))
	ok(t, two.login("ann", testPassword))
	o := parseOptions(t, one.post(pathLoginBegin, `{}`))
	parseOptions(t, two.post(pathLoginBegin, `{}`))
	ctx := context.Background()
	snap, _ := r.challenges.Load(ctx)
	var d challengesDoc
	if err := json.Unmarshal(snap.Data[challengesKey], &d); err != nil || len(d.Challenges) != 2 {
		t.Fatalf("%v %v", d, err)
	}
	pone, _ := r.a.svc.codec.open(one.cookie)
	ptwo, _ := r.a.svc.codec.open(two.cookie)
	from, to := challengeName(challengeKey{pone.SID, ceremonyLogin}), challengeName(challengeKey{ptwo.SID, ceremonyLogin})
	d.Challenges[to] = d.Challenges[from] // moved to the other session
	raw, _ := json.Marshal(d)
	if err := r.challenges.Save(ctx, snap, map[string][]byte{challengesKey: raw}); err != nil {
		t.Fatal(err)
	}
	expect(t, two.on(r.b).post(pathLoginFinish, assertionBody(k.assert(o))), 401, "challenge_expired")
}

// Of two answers to one challenge at the same moment on two replicas, one is
// looked at.
func TestSharedChallengeOneWinner(t *testing.T) {
	r := newReplicas(t, nil)
	r.a.passkeyUser("ann", []string{"k9w:viewer"})
	br := r.a.browser()
	ok(t, br.login("ann", testPassword))
	o := parseOptions(t, br.post(pathLoginBegin, `{}`))
	p, _ := r.a.svc.codec.open(br.cookie)
	var wg sync.WaitGroup
	var mu sync.Mutex
	taken := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := []*Service{r.a.svc, r.b.svc}[i%2]
			c, found, err := s.challenges.take(context.Background(), challengeKey{p.SID, ceremonyLogin}, p, r.a.clock.Now())
			if err != nil {
				t.Error(err)
			}
			if found {
				mu.Lock()
				defer mu.Unlock()
				taken++
				if c.data.Challenge != o.PublicKey.Challenge {
					t.Errorf("challenge %q", c.data.Challenge)
				}
			}
		}()
	}
	wg.Wait()
	if taken != 1 {
		t.Fatalf("taken %d times", taken)
	}
}

func TestSharedChallengesUnavailable(t *testing.T) {
	r := newReplicas(t, nil)
	k := r.a.passkeyUser("ann", []string{"k9w:viewer"})
	br := r.a.browser()
	ok(t, br.login("ann", testPassword))
	o := parseOptions(t, br.post(pathLoginBegin, `{}`))
	r.challenges.set(func(f *flaky) { f.down = true })
	expect(t, br.post(pathLoginFinish, assertionBody(k.assert(o))), 503, "auth_unavailable")
	expect(t, br.post(pathLoginBegin, `{}`), 503, "auth_unavailable")
	// Not spent while it could not be read, and no failed attempt.
	r.challenges.set(func(f *flaky) { f.down = false; f.conflicts = 3 })
	ok(t, br.on(r.b).post(pathLoginFinish, assertionBody(k.assert(o))))
}

func TestSharedChallengesAreBounded(t *testing.T) {
	r := newReplicas(t, nil)
	cs := r.a.svc.challenges.(*sharedChallengeStore)
	ctx, now := context.Background(), time.Unix(1_000_000, 0)
	put := func(user, sid string, at time.Time) {
		t.Helper()
		c := challenge{user: user, expires: at.Add(passkeyChallengeTTL)}
		c.data.Challenge = "c-" + sid
		if err := cs.put(ctx, challengeKey{sid, ceremonyLogin}, c, at); err != nil {
			t.Fatal(err)
		}
	}
	stored := func() int {
		snap, _ := r.challenges.Load(ctx)
		var d challengesDoc
		_ = json.Unmarshal(snap.Data[challengesKey], &d)
		return len(d.Challenges)
	}
	for i := range challengesPerAccount + 3 {
		put("ann", fmt.Sprintf("a%d", i), now.Add(time.Duration(i)*time.Second))
	}
	if n := stored(); n != challengesPerAccount {
		t.Fatalf("%d records for one account", n)
	}
	if _, found, _ := cs.take(ctx, challengeKey{"a0", ceremonyLogin}, payload{User: "ann"}, now); found {
		t.Fatal("the oldest was kept")
	}
	if _, found, _ := cs.take(ctx, challengeKey{fmt.Sprintf("a%d", challengesPerAccount+2), ceremonyLogin}, payload{User: "ann"}, now); !found {
		t.Fatal("the newest is gone")
	}
	// Asked for by another account, it is spent and not given.
	put("ann", "mine", now)
	if _, found, _ := cs.take(ctx, challengeKey{"mine", ceremonyLogin}, payload{User: "bob"}, now); found {
		t.Fatal("given to another account")
	}
	if _, found, _ := cs.take(ctx, challengeKey{"mine", ceremonyLogin}, payload{User: "ann"}, now); found {
		t.Fatal("given twice")
	}
	// Expired records go with the next change; big ones stay under the size.
	put("bob", "later", now.Add(time.Hour))
	if n := stored(); n != 1 {
		t.Fatalf("%d records after they expired", n)
	}
	for i := range 40 {
		c := challenge{user: fmt.Sprintf("u%d", i), expires: now.Add(time.Hour + passkeyChallengeTTL)}
		c.data.AllowedCredentialIDs = [][]byte{bytes.Repeat([]byte{1}, 20_000)}
		if err := cs.put(ctx, challengeKey{fmt.Sprintf("big%d", i), ceremonyLogin}, c, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	snap, _ := r.challenges.Load(ctx)
	if n := len(snap.Data[challengesKey]); n > maxChallengeBytes || stored() < 2 {
		t.Fatalf("%d bytes, %d records", n, stored())
	}
	// Damaged content is replaced.
	if err := r.challenges.Save(ctx, snap, map[string][]byte{challengesKey: []byte("{not json")}); err != nil {
		t.Fatal(err)
	}
	put("ann", "fresh", now)
	if stored() != 1 {
		t.Fatal("not replaced")
	}
}
