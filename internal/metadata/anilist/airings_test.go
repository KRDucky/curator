package anilist

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAiringsBatchesAndPages(t *testing.T) {
	var first any
	c, _ := newTest(t, func(r gqlRequest) (int, string, string) {
		page := int(r.Variables["page"].(float64))
		if page == 1 {
			first = r.Variables["from"]
		}
		if first != r.Variables["from"] || !strings.Contains(r.Query, "airingAt_greater:$from") {
			t.Error(r)
		}
		other := ""
		if page == 1 {
			other = `,"m22":{"pageInfo":{"hasNextPage":false},"airingSchedules":[]}`
		} else if strings.Contains(r.Query, "m22:") {
			t.Error("refetched completed title")
		}
		return 200, "", fmt.Sprintf(`{"data":{"m21":{"pageInfo":{"hasNextPage":%t},"airingSchedules":[{"mediaId":21,"episode":%d,"airingAt":1806840000}]}%s}}`, page < 5, page, other)
	})
	got, err := c.Airings(context.Background(), []string{"21", "22"})
	if err != nil || len(got["21"]) != 5 || got["21"][4].Episode != 5 || got["22"] == nil {
		t.Fatal(got, err)
	}
}

func TestAiringsRejectsWrongMediaAndMalformedPages(t *testing.T) {
	for _, body := range []string{
		`{"data":{"m21":{"pageInfo":{"hasNextPage":false},"airingSchedules":[{"mediaId":22,"episode":1,"airingAt":1806840000}]}}}`,
		`{"data":{"m21":null}}`,
		`{"data":{"m21":{"pageInfo":{"hasNextPage":false},"airingSchedules":null}}}`,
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
		_, _ = w.Write([]byte(`{"data":{"m21":{"pageInfo":{"hasNextPage":false},"airingSchedules":[]}}}`))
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

func TestAiringsKeepsCompleteTitlesAfterPartialAnswer(t *testing.T) {
	c, _ := newTest(t, func(r gqlRequest) (int, string, string) {
		if r.Variables["page"] == float64(1) {
			return 200, "", `{"data":{
 "m21":{"pageInfo":{"hasNextPage":true},"airingSchedules":[{"mediaId":21,"episode":1,"airingAt":1806840000}]},
 "m22":{"pageInfo":{"hasNextPage":false},"airingSchedules":[]},
 "m23":{"pageInfo":{"hasNextPage":false},"airingSchedules":[{"mediaId":24,"episode":2,"airingAt":1806840000}]}
 }}`
		}
		return 200, "", `{"data":{"m21":null}}`
	})
	got, err := c.Airings(context.Background(), []string{"21", "22", "23"})
	if err != nil || len(got) != 1 || got["22"] == nil {
		t.Fatal(got, err)
	}
}

func TestAiringsKeepCompleteSchedulesOnLaterHTTPFailure(t *testing.T) {
	c, _ := newTest(t, func(r gqlRequest) (int, string, string) {
		if r.Variables["page"] == float64(1) {
			return 200, "", `{"data":{
 "m21":{"pageInfo":{"hasNextPage":true},"airingSchedules":[{"mediaId":21,"episode":1,"airingAt":1806840000}]},
 "m22":{"pageInfo":{"hasNextPage":false},"airingSchedules":[{"mediaId":22,"episode":2,"airingAt":1806840001}]}
 }}`
		}
		return 503, "", "unavailable"
	})
	got, err := c.Airings(context.Background(), []string{"21", "22"})
	if err == nil || len(got) != 1 || len(got["22"]) != 1 || got["22"][0].Episode != 2 {
		t.Fatal(got, err)
	}
}
