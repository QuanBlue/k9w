package alerts

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	silencepb "github.com/prometheus/alertmanager/silence/silencepb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/QuanBlue/k9w/internal/alerts/am"
)

// The notification log refuses a channel ID that is not valid UTF-8; that is
// the one way a record can fail to be written.
const unstorableID = "\xff"

func TestDeliveryThatCannotBeRecordedIsStillSent(t *testing.T) {
	e := newEnv(t, nil)
	o := crashOpen(e, "a")
	setOpen(t, e, map[string]*Open{"a": o}, nil)
	sends := 0
	m := stubMessenger{kind: ChannelTelegram, send: func() (string, error) { sends++; return "1", nil }}
	fs := amOpenState(t, e, []deliveryTarget{{id: unstorableID, m: m}})
	fs.alerts["a"] = planned{o: o, a: alertOf(o, DefaultSettings(), e.clock.now(), time.Hour)}
	e.s.deliver(t.Context(), primaryID, DefaultSettings(), fs, []message{amDue(e, []string{"a"}, map[string][]string{unstorableID: {"a"}})})
	if sends != 1 || !strings.Contains(e.logs.String(), "cannot record a delivery") {
		t.Fatalf("sends %d, log %s", sends, e.logs.String())
	}
}

func TestOldDeliveryStateThatCannotBeMovedIsKept(t *testing.T) {
	e := newEnv(t, nil)
	o := crashOpen(e, "a")
	o.Sent = e.clock.now()
	setOpen(t, e, map[string]*Open{"a": o}, nil)
	fs := amOpenState(t, e, []deliveryTarget{{id: unstorableID}})
	e.s.migrateDeliveryState(t.Context(), primaryID, DefaultSettings(), fs)
	if !strings.Contains(e.logs.String(), "cannot move the delivery state") {
		t.Fatalf("log: %s", e.logs.String())
	}
	if rt := amRuntime(t, e); rt.AM != 0 {
		t.Fatalf("marked moved: %+v", rt)
	}
}

// A stored silence the API cannot express is left out of the list.
func TestSilenceListLeavesOutOneItCannotShow(t *testing.T) {
	e := newEnv(t, nil)
	x, err := am.LoadSilences(nil)
	if err != nil {
		t.Fatal(err)
	}
	set := func(n int) []*silencepb.MatcherSet {
		var out []*silencepb.MatcherSet
		for i := range n {
			out = append(out, &silencepb.MatcherSet{Matchers: []*silencepb.Matcher{am.Equal("n", strconv.Itoa(i))}})
		}
		return out
	}
	var ids []string
	for _, n := range []int{1, 2} {
		id, err := x.Add(&silencepb.Silence{MatcherSets: set(n), EndsAt: timestamppb.New(e.clock.now().Add(time.Hour))}, e.clock.now())
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	raw, err := x.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.s.mutateAM(t.Context(), clusterKey(primaryID, keySilences), func([]byte) ([]byte, error) { return raw, nil }); err != nil {
		t.Fatal(err)
	}
	got, err := e.s.Silences(t.Context(), primaryID)
	if err != nil || len(got) != 1 || *got[0].ID != ids[0] {
		t.Fatalf("%v %v", got, err)
	}
}

// An edit of a private message into another command is not run again.
func TestPrivateEditIntoACommandIsIgnored(t *testing.T) {
	e := newPrivateEnv(t, nil)
	m := update(700, 700, "/lock").Message
	m.edited = true
	e.s.onPrivateMessage(t.Context(), tgClientFor(t, e, testToken), tokenHash(testToken), botSelf{id: 42, name: "k9w_test_bot"}, m, []string{primaryID})
	if got := e.tg.messages(); len(got) != 0 {
		t.Fatalf("answered: %+v", got)
	}
}

func TestBotChatsOfABadClusterName(t *testing.T) {
	e := newEnv(t, nil)
	if _, err := e.s.TelegramChats(t.Context(), "bad cluster!", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err %v", err)
	}
}
