package anilist

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAiringsBatchesAndPages(t *testing.T) {
	c, _ := newTest(t, func(r gqlRequest) (int, string, string) {
		if !strings.Contains(r.Query, "notYetAired: true") {
			t.Error(r.Query)
		}
		if r.Variables["page"] == float64(1) {
			return 200, "", `{"data":{"Page":{"media":[{"id":21,"airingSchedule":{"pageInfo":{"hasNextPage":true},"nodes":[{"mediaId":21,"episode":1,"airingAt":1806840000}]}},{"id":22,"airingSchedule":{"pageInfo":{"hasNextPage":false},"nodes":[]}}]}}}`
		}
		if len(r.Variables["ids"].([]any)) != 1 {
			t.Error(r.Variables)
		}
		return 200, "", `{"data":{"Page":{"media":[{"id":21,"airingSchedule":{"pageInfo":{"hasNextPage":false},"nodes":[{"mediaId":21,"episode":2,"airingAt":1807444800}]}}]}}}`
	})
	got, err := c.Airings(context.Background(), []string{"21", "22"})
	if err != nil || len(got["21"]) != 2 || got["21"][1].Episode != 2 || got["22"] == nil {
		t.Fatal(got, err)
	}
}

func TestAiringsRejectsWrongMediaAndMalformedPages(t *testing.T) {
	for _, body := range []string{
		`{"data":{"Page":{"media":[{"id":21,"airingSchedule":{"pageInfo":{"hasNextPage":false},"nodes":[{"mediaId":22,"episode":1,"airingAt":1806840000}]}}]}}}`,
		`{"data":{"Page":null}}`,
		`{"data":{"Page":{"media":[{"id":21,"airingSchedule":null}]}}}`,
	} {
		c, _ := newTest(t, func(gqlRequest) (int, string, string) { return 200, "", body })
		if _, err := c.Airings(context.Background(), []string{"21"}); err == nil {
			t.Fatalf("accepted %s", body)
		}
	}
}

func TestAiringsSharesBudgetWithMetadata(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("X-RateLimit-Remaining", "1")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"Page":{"media":[]}}}`))
	}))
	defer server.Close()
	c, err := New(Config{BaseURL: server.URL, HTTP: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Airings(context.Background(), []string{"21"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.Title(ctx, "21"); err == nil || requests.Load() != 1 {
		t.Fatalf("expected shared budget pause, calls=%d err=%v", requests.Load(), err)
	}
}
