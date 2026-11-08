package service

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"math"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"qinglong-go/internal/i18n"
)

// resolveSMTPHost turns the service name the settings page stores ("QQ",
// "163", or a bare hostname) into the host/port/TLS triple net/smtp needs.
func resolveSMTPHost(service string) (host, port string, implicitTLS bool, ok bool) {
	service = strings.TrimSpace(service)
	if service == "" {
		return "", "", false, false
	}
	// An explicit host:port lets an operator point at a relay the well-known
	// service table does not cover (and keeps the tests off port 465).
	if host, port, ok := strings.Cut(service, ":"); ok && host != "" && port != "" {
		return host, port, port == "465", true
	}
	if strings.Contains(service, ".") {
		return service, "465", true, true
	}
	if known, found := smtpServiceHosts[strings.ToLower(service)]; found {
		return known.host, known.port, known.ssl, true
	}
	return "", "", false, false
}

// email implements the settings page's mail channel (nodemailer in Node).
// net/smtp has no context support, so the connection is dialled with the same
// 15s budget the other channels use.
func (s *NotifyService) email(ctx context.Context, title, content string, params map[string]string) (bool, error) {
	user := strings.TrimSpace(params["emailUser"])
	pass := params["emailPass"]
	if user == "" || pass == "" {
		return false, nil
	}
	service := params["emailService"]
	host, port, implicitTLS, ok := resolveSMTPHost(service)
	if !ok {
		return false, fmt.Errorf("unsupported mail service %q", service)
	}
	recipients := splitMailRecipients(params["emailTo"])
	if len(recipients) == 0 {
		recipients = []string{user}
	}

	message := buildMailMessage(user, recipients, title, content)
	deadline := time.Now().Add(s.notifyTimeout())
	address := net.JoinHostPort(host, port)

	var client *smtp.Client
	if implicitTLS {
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Until(deadline)},
			"tcp", address, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err != nil {
			return false, fmt.Errorf("dial %s: %w", address, err)
		}
		client, err = smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return false, fmt.Errorf("smtp handshake: %w", err)
		}
	} else {
		conn, err := net.DialTimeout("tcp", address, time.Until(deadline))
		if err != nil {
			return false, fmt.Errorf("dial %s: %w", address, err)
		}
		client, err = smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return false, fmt.Errorf("smtp handshake: %w", err)
		}
		if supports, _ := client.Extension("STARTTLS"); supports {
			if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
				_ = client.Close()
				return false, fmt.Errorf("starttls: %w", err)
			}
		}
	}
	defer func() { _ = client.Close() }()

	if supports, _ := client.Extension("AUTH"); supports {
		if err := client.Auth(smtp.PlainAuth("", user, pass, host)); err != nil {
			return false, fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := client.Mail(user); err != nil {
		return false, fmt.Errorf("smtp mail from: %w", err)
	}
	for _, recipient := range recipients {
		if err := client.Rcpt(recipient); err != nil {
			return false, fmt.Errorf("smtp rcpt %s: %w", recipient, err)
		}
	}
	writer, err := client.Data()
	if err != nil {
		return false, fmt.Errorf("smtp data: %w", err)
	}
	if _, err := writer.Write(message); err != nil {
		_ = writer.Close()
		return false, fmt.Errorf("smtp write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return false, fmt.Errorf("smtp finish: %w", err)
	}
	_ = client.Quit()
	return true, nil
}

// notifyTimeout keeps the mail path in line with the HTTP channels.
func (s *NotifyService) notifyTimeout() time.Duration {
	if s.client != nil && s.client.Timeout > 0 {
		return s.client.Timeout
	}
	return 15 * time.Second
}

// splitMailRecipients accepts the semicolon separated list the settings page
// stores, falling back to commas when an operator pasted a comma list.
func splitMailRecipients(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r == ';' || r == '；' || r == ',' })
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if trimmed := strings.TrimSpace(field); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// buildMailMessage renders the RFC 5322 message nodemailer would send: the body
// is HTML with newlines turned into <br/>, matching Node's `${content.replace(
// /\n/g, '<br/>')}`.
func buildMailMessage(from string, to []string, title, content string) []byte {
	name := mime.BEncoding.Encode("utf-8", i18n.T("青龙快讯"))
	subject := mime.QEncoding.Encode("utf-8", title)
	body := strings.ReplaceAll(content, "\n", "<br/>")

	var builder strings.Builder
	fmt.Fprintf(&builder, "From: %s <%s>\r\n", name, from)
	fmt.Fprintf(&builder, "To: %s\r\n", strings.Join(to, ", "))
	fmt.Fprintf(&builder, "Subject: %s\r\n", subject)
	fmt.Fprintf(&builder, "Date: %s\r\n", time.Now().Format(time.RFC1123Z))
	builder.WriteString("MIME-Version: 1.0\r\n")
	builder.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	builder.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	for len(encoded) > 76 {
		builder.WriteString(encoded[:76])
		builder.WriteString("\r\n")
		encoded = encoded[76:]
	}
	builder.WriteString(encoded)
	builder.WriteString("\r\n")
	return []byte(builder.String())
}

// weWorkApp implements 企业微信应用消息. weWorkAppKey is
// `corpid,corpsecret,touser,agentid[,thumb_media_id]`; thumb `1` sends a text
// message, `0` a textcard, anything else an mpnews article (Node's switch).
func (s *NotifyService) weWorkApp(ctx context.Context, title, content string, params map[string]string) (bool, error) {
	key := strings.TrimSpace(params["weWorkAppKey"])
	if key == "" {
		return false, nil
	}
	origin := firstNonEmptyString(params["weWorkOrigin"], "https://qyapi.weixin.qq.com")
	origin = strings.TrimRight(origin, "/")

	parts := strings.Split(key, ",")
	for len(parts) < 4 {
		parts = append(parts, "")
	}
	corpID, corpSecret, toUser, agentID := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]),
		strings.TrimSpace(parts[2]), strings.TrimSpace(parts[3])
	thumb := "1"
	if len(parts) > 4 && strings.TrimSpace(parts[4]) != "" {
		thumb = strings.TrimSpace(parts[4])
	}
	if corpID == "" || corpSecret == "" || agentID == "" {
		return false, fmt.Errorf("weWorkAppKey must be corpid,corpsecret,touser,agentid")
	}

	token, err := s.postJSON(ctx, origin+"/cgi-bin/gettoken",
		map[string]any{"corpid": corpID, "corpsecret": corpSecret}, nil)
	if err != nil {
		return false, err
	}
	access := scalarString(token["access_token"])
	if access == "" {
		return false, fmt.Errorf("no access_token: %v", token["errmsg"])
	}

	payload := map[string]any{"touser": toUser, "agentid": agentID, "safe": "0"}
	switch thumb {
	case "0":
		payload["msgtype"] = "textcard"
		payload["textcard"] = map[string]any{
			"title":       title,
			"description": content,
			"url":         "https://github.com/whyour/qinglong",
			"btntxt":      i18n.T("更多"),
		}
	case "1":
		payload["msgtype"] = "text"
		payload["text"] = map[string]any{"content": title + "\n\n" + content}
	default:
		payload["msgtype"] = "mpnews"
		payload["mpnews"] = map[string]any{
			"articles": []any{map[string]any{
				"title":              title,
				"thumb_media_id":     thumb,
				"author":             i18n.T("智能助手"),
				"content_source_url": "",
				"content":            strings.ReplaceAll(content, "\n", "<br/>"),
				"digest":             content,
			}},
		}
	}

	result, err := s.postJSON(ctx, origin+"/cgi-bin/message/send?access_token="+access, payload, nil)
	if err != nil {
		return false, err
	}
	if code := scalarString(result["errcode"]); code != "0" && code != "" {
		return false, fmt.Errorf("errcode %s: %v", code, result["errmsg"])
	}
	return true, nil
}

// scalarString renders a decoded JSON scalar as text.
func scalarString(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		// JSON numbers decode to float64; codes like errcode must read "0",
		// not "0.000000".
		if typed == math.Trunc(typed) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", typed)
	}
}
