package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResolveSMTPHost(t *testing.T) {
	cases := []struct {
		service string
		host    string
		port    string
		ssl     bool
		ok      bool
	}{
		{"QQ", "smtp.qq.com", "465", true, true},
		{"163", "smtp.163.com", "465", true, true},
		{"Outlook", "smtp.office365.com", "587", false, true},
		{"smtp.example.test", "smtp.example.test", "465", true, true},
		{"127.0.0.1:2525", "127.0.0.1", "2525", false, true},
		{"mail.example.test:465", "mail.example.test", "465", true, true},
		{"", "", "", false, false},
		{"no-such-service", "", "", false, false},
	}
	for _, item := range cases {
		host, port, ssl, ok := resolveSMTPHost(item.service)
		if host != item.host || port != item.port || ssl != item.ssl || ok != item.ok {
			t.Errorf("resolveSMTPHost(%q) = %q %q %v %v, want %q %q %v %v",
				item.service, host, port, ssl, ok, item.host, item.port, item.ssl, item.ok)
		}
	}
}

// The message has to be a valid RFC 5322 mail: encoded subject (Chinese),
// HTML body, base64 so 8-bit content survives every relay.
func TestBuildMailMessage(t *testing.T) {
	raw := string(buildMailMessage("sender@example.test", []string{"a@example.test", "b@example.test"},
		"青龙通知", "第一行\n第二行"))
	for _, want := range []string{
		"From: ", "sender@example.test",
		"To: a@example.test, b@example.test",
		"Subject: =?utf-8?",
		"Content-Type: text/html; charset=UTF-8",
		"Content-Transfer-Encoding: base64",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("message is missing %q:\n%s", want, raw)
		}
	}
	body := raw[strings.Index(raw, "\r\n\r\n")+4:]
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.TrimSpace(body), "\r\n", ""))
	if err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if string(decoded) != "第一行<br/>第二行" {
		t.Errorf("body = %q, want the <br/> joined text", decoded)
	}
}

// weWorkApp is two calls: gettoken, then message/send with the token.
func TestWeWorkAppSendsTextMessage(t *testing.T) {
	var tokenBody, sendBody map[string]any
	sendQuery := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			_ = json.Unmarshal(raw, &tokenBody)
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"tok-1","expires_in":7200}`))
		case "/cgi-bin/message/send":
			sendQuery = r.URL.RawQuery
			_ = json.Unmarshal(raw, &sendBody)
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	svc := NewNotifyService(nil, nil, nil)
	ok, err := svc.weWorkApp(context.Background(), "标题", "正文", map[string]string{
		"weWorkAppKey": "corp-id,corp-secret,@all,1000002,1",
		"weWorkOrigin": server.URL,
	})
	if !ok || err != nil {
		t.Fatalf("weWorkApp = %v, %v", ok, err)
	}
	if tokenBody["corpid"] != "corp-id" || tokenBody["corpsecret"] != "corp-secret" {
		t.Errorf("gettoken body = %v", tokenBody)
	}
	if sendQuery != "access_token=tok-1" {
		t.Errorf("send query = %q", sendQuery)
	}
	if sendBody["msgtype"] != "text" || sendBody["touser"] != "@all" || sendBody["agentid"] != "1000002" {
		t.Errorf("send body = %v", sendBody)
	}
	text, _ := sendBody["text"].(map[string]any)
	if !strings.Contains(scalarString(text["content"]), "标题") {
		t.Errorf("text content = %v", text)
	}
}

// A non-zero errcode must surface as a failure, which is what makes the
// settings page refuse to save a broken configuration.
func TestWeWorkAppReportsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/gettoken") {
			_, _ = w.Write([]byte(`{"errcode":0,"access_token":"tok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"errcode":60020,"errmsg":"not allow to access from your ip"}`))
	}))
	defer server.Close()

	svc := NewNotifyService(nil, nil, nil)
	ok, err := svc.weWorkApp(context.Background(), "t", "c", map[string]string{
		"weWorkAppKey": "id,secret,@all,1,1",
		"weWorkOrigin": server.URL,
	})
	if ok || err == nil {
		t.Fatalf("weWorkApp = %v, %v, want a failure", ok, err)
	}
	if !strings.Contains(err.Error(), "60020") {
		t.Errorf("error = %v, want the errcode", err)
	}
}
