package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSpeedLimitUI(t *testing.T) {
	for _, want := range []string{`id="speed-limit"`, `达标数量上限`, `0 不限`, `不是尝试次数`} {
		if !strings.Contains(indexHTML, want) {
			t.Fatalf("missing %s", want)
		}
	}
	for _, want := range []string{`speed_limit:Number($('speed-limit').value)`, `Number.isInteger(q.speed_limit)`, `q.speed_limit>20000`, `r.request.speed_limit||0`} {
		if !strings.Contains(appJS, want) {
			t.Fatalf("missing %s", want)
		}
	}
}

func TestSpeedLimitValidationAndLegacyDefault(t *testing.T) {
	for _, v := range []string{"-1", "20001", "1.5", "null", `"1"`, "true"} {
		_, e := decodeRequest(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(`{"sources":["a.txt"],"speed_limit":`+v+`}`)))
		if e == nil {
			t.Fatalf("accepted invalid speed_limit %s", v)
		}
	}
	q, e := decodeRequest(httptest.NewRecorder(), httptest.NewRequest("POST", "/", strings.NewReader(`{"sources":["a.txt"]}`)))
	if e != nil || q.SpeedLimit != 0 {
		t.Fatal(q, e)
	}
	var old Run
	if e = json.Unmarshal([]byte(`{"request":{"sources":["a.txt"]}}`), &old); e != nil || old.Request.SpeedLimit != 0 {
		t.Fatal(old, e)
	}
}

func TestSpeedLimitRequestToNativeAndPersistence(t *testing.T) {
	for _, value := range []string{"0", "1", "20000"} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"sources":["a.txt"],"limit":2,"speed_limit":`+value+`,"min_mbps":8}`))
		q, err := decodeRequest(httptest.NewRecorder(), req)
		if err != nil {
			t.Fatal("valid speed_limit rejected", err)
		}
		args := strings.Join(configuredArgs("/x", q), " ")
		native := value
		if value == "0" {
			native = "20001"
		}
		for _, want := range []string{"-nsbspeedlimit " + native + " ", "-nsbresultlimit 20001 ", "-nsbspeedtest 1 ", "-nsbspeedmin 1 ", "-nsbqualified=false"} {
			if !strings.Contains(args, want) {
				t.Fatal(args, want)
			}
		}
		s := newServer(t.TempDir())
		r := &Run{ID: "20261112T080000.000000000", Request: q}
		s.save(r)
		loaded, e := s.load(r.ID)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := json.Marshal(loaded.Request)
		if !strings.Contains(string(b), `"speed_limit":`+value) {
			t.Fatal(string(b))
		}
	}
}
