// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package alerts

import (
	"errors"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	type want struct {
		key, title string
		recovered  bool
		inMessage  string
	}
	for _, tc := range []struct {
		name, format, body string
		want               []want
		test               bool
		err                string
	}{
		{name: "generic firing", format: FormatGeneric,
			body: `{"key":"disk-nas","title":"NAS disk 91% full","message":"Volume 1"}`,
			want: []want{{"disk-nas", "NAS disk 91% full", false, "Volume 1"}}},
		{name: "generic resolved synonym, key from title", format: FormatGeneric,
			body: `{"status":"OK","title":"Backup failed"}`,
			want: []want{{"Backup failed", "Backup failed", true, ""}}},
		{name: "generic bad status", format: FormatGeneric, body: `{"status":"maybe","title":"x"}`, err: "status must be"},
		{name: "generic no title", format: FormatGeneric, body: `{"key":"x"}`, err: "title is required"},
		{name: "not json", format: FormatGeneric, body: `data=%7B%7D`, err: "JSON object"},
		{name: "wrong type", format: FormatGeneric, body: `{"title":5}`, err: "title should be a string"},
		{name: "control characters flattened", format: FormatGeneric,
			body: `{"key":"a\nb","title":"line\r\none\u0000"}`,
			want: []want{{"a b", "line one", false, ""}}},

		{name: "grafana group", format: FormatGrafana, body: `{"receiver":"linnet","status":"firing","alerts":[
			{"status":"firing","labels":{"alertname":"High memory","instance":"web1"},"annotations":{"description":"RAM 95%"},"fingerprint":"c6eadffa33fcdf37","values":{"B":95.2},"generatorURL":"https://grafana.example/alerting/1"},
			{"status":"resolved","labels":{"alertname":"Disk"},"annotations":{"summary":"disk full"},"fingerprint":"bc97ff14869b13e3"}]}`,
			want: []want{
				{"c6eadffa33fcdf37", "High memory on web1", false, "RAM 95%\n\nValues: B = 95.2"},
				{"bc97ff14869b13e3", "Disk: disk full", true, "disk full"},
			}},
		{name: "grafana no fingerprint", format: FormatGrafana,
			body: `{"alerts":[{"status":"firing","labels":{"alertname":"X","a":"1"}}]}`,
			want: []want{{"labels:", "X", false, "Labels: a=1 alertname=X"}}},
		{name: "grafana test", format: FormatGrafana, body: `{"alerts":[]}`, test: true},
		{name: "grafana bad status", format: FormatGrafana, body: `{"alerts":[{"status":"pending"}]}`, err: "firing or resolved"},
		{name: "grafana missing alerts", format: FormatGrafana, body: `{"title":"x"}`, err: "no alerts"},

		{name: "kuma down", format: FormatUptimeKuma,
			body: `{"heartbeat":{"status":0,"msg":"timeout of 48000ms exceeded"},"monitor":{"id":7,"name":"Intranet","url":"https://intranet.example"},"msg":"[Intranet] [🔴 Down] timeout"}`,
			want: []want{{"monitor:7", "Intranet is down", false, "timeout of 48000ms exceeded\n\nMonitor: <https://intranet.example>"}}},
		{name: "kuma up", format: FormatUptimeKuma,
			body: `{"heartbeat":{"status":1,"msg":"200 - OK"},"monitor":{"id":7,"name":"Intranet","hostname":"10.0.0.5"}}`,
			want: []want{{"monitor:7", "Intranet is up", true, "Host: 10.0.0.5"}}},
		{name: "kuma pending", format: FormatUptimeKuma, body: `{"heartbeat":{"status":2},"monitor":{"id":7,"name":"x"}}`},
		{name: "kuma test", format: FormatUptimeKuma, body: `{"heartbeat":null,"monitor":null,"msg":"Uptime Kuma Testing"}`, test: true},

		{name: "beszel threshold", format: FormatBeszel, body: `{"title":"nas CPU above threshold","message":"CPU averaged 63.53%"}`,
			want: []want{{"nas CPU threshold", "nas CPU above threshold", false, "63.53"}}},
		{name: "beszel threshold recovered", format: FormatBeszel, body: `{"title":"nas CPU below threshold","message":"CPU averaged 20%"}`,
			want: []want{{"nas CPU threshold", "nas CPU above threshold", true, ""}}},
		{name: "beszel down with emoji", format: FormatBeszel, body: `{"title":"Connection to nas is down 🔴","message":"x"}`,
			want: []want{{"connection:nas", "Connection to nas is down", false, ""}}},
		{name: "beszel up", format: FormatBeszel, body: `{"title":"Connection to nas is up ✅"}`,
			want: []want{{"connection:nas", "Connection to nas is down", true, ""}}},
		{name: "beszel other", format: FormatBeszel, body: `{"title":"Something new"}`,
			want: []want{{"Something new", "Something new", false, ""}}},
	} {
		ns, err := Parse(tc.format, []byte(tc.body))
		if tc.err != "" {
			var pe *ErrPayload
			if !errors.As(err, &pe) || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if tc.test {
			if len(ns) != 1 || !ns[0].Test {
				t.Errorf("%s: %+v, want a test", tc.name, ns)
			}
			continue
		}
		if len(ns) != len(tc.want) {
			t.Errorf("%s: %+v", tc.name, ns)
			continue
		}
		for i, w := range tc.want {
			n := ns[i]
			if !strings.HasPrefix(n.Key, w.key) || n.Title != w.title || n.Recovered != w.recovered || !strings.Contains(n.Message, w.inMessage) {
				t.Errorf("%s[%d]: %+v, want %+v", tc.name, i, n, w)
			}
		}
	}
}

func TestParseLimits(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"alerts":[`)
	for i := range maxPerBody + 1 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"status":"firing","fingerprint":"f","labels":{"alertname":"a"}}`)
	}
	b.WriteString(`]}`)
	if _, err := Parse(FormatGrafana, []byte(b.String())); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("too many alerts: %v", err)
	}
	ns, err := Parse(FormatGeneric, []byte(`{"key":"`+strings.Repeat("k", 300)+`","title":"`+strings.Repeat("é", 400)+`"}`))
	if err != nil || len(ns[0].Key) != maxKeyLen || len(ns[0].Title) > maxTitleLen || !strings.HasSuffix(ns[0].Title, "é") {
		t.Errorf("clipping: %v %d %d", err, len(ns[0].Key), len(ns[0].Title))
	}
}

func TestEscapeMD(t *testing.T) {
	if got := description(Notification{Key: "a`b", Message: "m"}, "*Ops* [x](javascript:1)"); !strings.Contains(got, `\*Ops\* \[x\](javascript:1)`) || !strings.Contains(got, "`a'b`") {
		t.Errorf("description %q", got)
	}
}
