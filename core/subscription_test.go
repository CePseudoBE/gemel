package core

import (
	"errors"
	"strings"
	"testing"
)

func TestSubscriptionMatches(t *testing.T) {
	room := EntityID{typ: "Room", local: "1"}
	change := Change{EntityID: room, Name: "co2"}
	tests := []struct {
		name         string
		subscription Subscription
		want         bool
	}{
		{"type", Subscription{Entities: []EntitySelector{{Type: "Room"}}}, true},
		{"other type", Subscription{Entities: []EntitySelector{{Type: "Floor"}}}, false},
		{"second selector", Subscription{Entities: []EntitySelector{{Type: "Floor"}, {Type: "Room"}}}, true},
		{"entity", Subscription{Entities: []EntitySelector{{Type: "Room", ID: room}}}, true},
		{"other entity", Subscription{Entities: []EntitySelector{{Type: "Room", ID: EntityID{typ: "Room", local: "2"}}}}, false},
		{"attribute", Subscription{Attributes: []string{"temperature", "co2"}}, true},
		{"other attribute", Subscription{Attributes: []string{"temperature"}}, false},
		{"type but other attribute", Subscription{Entities: []EntitySelector{{Type: "Room"}}, Attributes: []string{"temperature"}}, false},
	}
	for _, tt := range tests {
		if got := tt.subscription.Matches(change); got != tt.want {
			t.Errorf("%s: Matches() = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestValidateSubscription(t *testing.T) {
	valid := func() Subscription {
		return Subscription{
			ID:         EntityID{typ: "Subscription", local: "1"},
			Entities:   []EntitySelector{{Type: "Room"}},
			Attributes: []string{"co2"},
			Endpoint:   "http://192.168.1.5:8080/hook?key=s3cret",
		}
	}
	if err := ValidateSubscription(valid()); err != nil {
		t.Fatalf("ValidateSubscription() error = %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*Subscription)
	}{
		{"no ID", func(s *Subscription) { s.ID = EntityID{} }},
		{"ID of an entity", func(s *Subscription) { s.ID = EntityID{typ: "Room", local: "1"} }},
		{"nothing to watch", func(s *Subscription) { s.Entities, s.Attributes = nil, nil }},
		{"selector without a type", func(s *Subscription) { s.Entities[0].Type = "" }},
		{"selector with a bad type", func(s *Subscription) { s.Entities[0].Type = "Room:1" }},
		{"selector with another type than its ID", func(s *Subscription) { s.Entities[0].ID = EntityID{typ: "Floor", local: "1"} }},
		{"too many selectors", func(s *Subscription) { s.Entities = make([]EntitySelector, 101) }},
		{"too many attributes", func(s *Subscription) { s.Attributes = strings.Split(strings.Repeat("a,", 100)+"a", ",") }},
		{"bad attribute", func(s *Subscription) { s.Attributes = []string{"type"} }},
		{"no endpoint", func(s *Subscription) { s.Endpoint = "" }},
		{"other scheme", func(s *Subscription) { s.Endpoint = "mqtt://s3cret" }},
		{"no host", func(s *Subscription) { s.Endpoint = "http:///s3cret" }},
		{"port out of range", func(s *Subscription) { s.Endpoint = "http://example.test:99999/s3cret" }},
		{"port zero", func(s *Subscription) { s.Endpoint = "http://example.test:0/s3cret" }},
		{"user", func(s *Subscription) { s.Endpoint = "http://a:s3cret@example.test" }},
		{"fragment", func(s *Subscription) { s.Endpoint = "http://example.test/#s3cret" }},
		{"control character", func(s *Subscription) { s.Endpoint = "http://example.test/s3cret\n" }},
		{"too long", func(s *Subscription) { s.Endpoint = "http://example.test/" + strings.Repeat("a", 2048) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := valid()
			tt.mutate(&s)
			err := ValidateSubscription(s)
			if !errors.Is(err, ErrInvalidSubscription) {
				t.Fatalf("ValidateSubscription() error = %v, want ErrInvalidSubscription", err)
			}
			if strings.Contains(err.Error(), "s3cret") {
				t.Errorf("error %q holds the endpoint", err)
			}
		})
	}
}
