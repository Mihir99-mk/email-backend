package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

var wordDecoder = mime.WordDecoder{CharsetReader: charset.NewReaderLabel}

func parseEmail(raw []byte) (sender, subject, body string, err error) {
	mailMessage, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return "", "", "", err
	}
	sender = decodeHeader(mailMessage.Header.Get("From"))
	subject = decodeHeader(mailMessage.Header.Get("Subject"))
	plain, markup, err := emailParts(textproto.MIMEHeader(mailMessage.Header), mailMessage.Body, 0)
	if err != nil {
		return "", "", "", err
	}
	if strings.TrimSpace(plain) == "" {
		plain = htmlText(markup)
	}
	return sender, subject, strings.TrimSpace(plain), nil
}

func decodeHeader(value string) string {
	decoded, err := wordDecoder.DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}

func emailParts(headers textproto.MIMEHeader, body io.Reader, depth int) (plain, markup string, err error) {
	if depth > 12 {
		return "", "", errors.New("email exceeds MIME nesting limit")
	}
	disposition, params, _ := mime.ParseMediaType(headers.Get("Content-Disposition"))
	if disposition == "attachment" || params["filename"] != "" {
		return "", "", nil
	}
	contentType := headers.Get("Content-Type")
	if contentType == "" {
		contentType = "text/plain"
	}
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", "", err
	}
	if params["name"] != "" {
		return "", "", nil
	}
	switch strings.ToLower(headers.Get("Content-Transfer-Encoding")) {
	case "base64":
		body = base64.NewDecoder(base64.StdEncoding, body)
	case "quoted-printable":
		body = quotedprintable.NewReader(body)
	}
	if strings.HasPrefix(kind, "multipart/") {
		if params["boundary"] == "" {
			return "", "", errors.New("missing MIME boundary")
		}
		reader := multipart.NewReader(body, params["boundary"])
		var texts, htmlParts []string
		for {
			part, err := reader.NextRawPart()
			if err == io.EOF {
				return strings.Join(texts, "\n\n"), strings.Join(htmlParts, "\n"), nil
			}
			if err != nil {
				return "", "", err
			}
			textPart, htmlPart, err := emailParts(part.Header, part, depth+1)
			if err != nil {
				return "", "", err
			}
			if textPart != "" {
				texts = append(texts, textPart)
			}
			if htmlPart != "" {
				htmlParts = append(htmlParts, htmlPart)
			}
		}
	}

	if kind != "text/plain" && kind != "text/html" {
		return "", "", nil
	}
	if label := params["charset"]; label != "" {
		if decoded, err := charset.NewReaderLabel(label, body); err == nil {
			body = decoded
		}
	}
	value, err := io.ReadAll(body)
	if kind == "text/html" {
		return "", string(value), err
	}
	return string(value), "", err
}

func htmlText(markup string) string {
	tokenizer := html.NewTokenizer(strings.NewReader(markup))
	var output strings.Builder
	var hidden string
	for {
		tokenType := tokenizer.Next()
		switch tokenType {
		case html.ErrorToken:
			return output.String()
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, _ := tokenizer.TagName()
			tag := string(name)
			if hidden != "" {
				if tokenType == html.EndTagToken && tag == hidden {
					hidden = ""
				}
				continue
			}
			switch tag {
			case "head", "script", "style":
				if tokenType == html.StartTagToken {
					hidden = tag
				}
			case "br", "p", "div", "li", "tr":
				output.WriteByte('\n')
			}
		case html.TextToken:
			if hidden == "" {
				output.Write(tokenizer.Text())
			}
		}
	}
}
