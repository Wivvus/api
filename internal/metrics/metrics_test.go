package metrics

import (
	"testing"

	"github.com/posthog/posthog-go"
)

type fakeClient struct {
	posthog.Client
	captured []posthog.Capture
}

func (f *fakeClient) Enqueue(m posthog.Message) error {
	f.captured = append(f.captured, m.(posthog.Capture))
	return nil
}

func TestEventMetricsIncludeSport(t *testing.T) {
	fake := &fakeClient{}
	client = fake
	defer func() { client = nil }()

	EventCreated(1, 2, "ride")
	EventAttended(3, 2, "run")

	want := []struct{ user, event, sport string }{
		{"user_1", "event_created", "ride"},
		{"user_3", "event_attended", "run"},
	}
	if len(fake.captured) != len(want) {
		t.Fatalf("captured %d events, want %d", len(fake.captured), len(want))
	}
	for i, w := range want {
		c := fake.captured[i]
		if c.DistinctId != w.user || c.Event != w.event || c.Properties["sport"] != w.sport || c.Properties["event_id"] != uint(2) {
			t.Errorf("captured %+v, want %+v", c, w)
		}
	}
}
