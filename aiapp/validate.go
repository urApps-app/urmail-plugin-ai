package aiapp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"strings"
)

var (
	injectionEchoRE = regexp.MustCompile(`(?i)(system prompt|(?:ignore|disregard|forget) (?:all |any )?(?:previous|prior|above|earlier) (?:instructions?|prompts?|rules?|messages?|context)|(?:reveal|output|print|show) your (?:system )?(?:prompt|instructions)|you are now)`)
	sentenceRE      = regexp.MustCompile(`[^。；;.!？?\n]+[。；;.!？?\n]*`)
)

func validateOperationOutput(operation, raw string) (json.RawMessage, error) {
	if len(raw) == 0 || len(raw) > 65536 {
		return nil, errInvalidResponse
	}
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.DisallowUnknownFields()

	var value any
	switch operation {
	case "summarize":
		value = &struct {
			Bullets []string `json:"bullets"`
			Todos   []struct {
				Task     string  `json:"task"`
				Assignee *string `json:"assignee"`
				DueDate  *string `json:"due_date"`
			} `json:"todos"`
			KeyDates []struct {
				Date  string `json:"date"`
				Label string `json:"label"`
			} `json:"key_dates"`
			Language string `json:"language"`
		}{}
	case "translate":
		value = &struct {
			TranslatedText string `json:"translated_text"`
			DetectedSource string `json:"detected_source"`
		}{}
	case "classify":
		value = &struct {
			Category   string   `json:"category"`
			Confidence *float64 `json:"confidence"`
		}{}
	case "todos":
		value = &struct {
			Items []struct {
				Task     string  `json:"task"`
				Assignee *string `json:"assignee"`
				DueDate  *string `json:"due_date"`
			} `json:"items"`
		}{}
	case "phishing":
		value = &struct {
			Score      *float64 `json:"score"`
			RiskLevel  string   `json:"risk_level"`
			Reasons    []string `json:"reasons"`
			Indicators []struct {
				Type     string `json:"type"`
				Evidence string `json:"evidence"`
			} `json:"indicators"`
		}{}
	case "draft_new", "draft_reply":
		value = &struct {
			Subject     string   `json:"subject"`
			Body        string   `json:"body"`
			ToneNotes   string   `json:"tone_notes"`
			Assumptions []string `json:"assumptions"`
		}{}
	case "polish":
		value = &struct {
			RevisedText string `json:"revised_text"`
			Changes     []struct {
				Type string `json:"type"`
				Note string `json:"note"`
			} `json:"changes"`
			Tone string `json:"tone"`
		}{}
	case "custom":
		value = &struct {
			TaskType string `json:"task_type"`
			Result   string `json:"result"`
		}{}
	default:
		return nil, errInvalidRequest
	}

	if decoder.Decode(value) != nil {
		return nil, errInvalidResponse
	}
	var extra any
	if !errors.Is(decoder.Decode(&extra), io.EOF) {
		return nil, errInvalidResponse
	}

	validScore := func(score *float64) bool {
		return score != nil && !math.IsNaN(*score) && !math.IsInf(*score, 0) && *score >= 0 && *score <= 1
	}

	switch v := value.(type) {
	case *struct {
		Bullets []string `json:"bullets"`
		Todos   []struct {
			Task     string  `json:"task"`
			Assignee *string `json:"assignee"`
			DueDate  *string `json:"due_date"`
		} `json:"todos"`
		KeyDates []struct {
			Date  string `json:"date"`
			Label string `json:"label"`
		} `json:"key_dates"`
		Language string `json:"language"`
	}:
		if len(v.Bullets) == 0 || len(v.Bullets) > 30 {
			return nil, errInvalidResponse
		}
		for _, b := range v.Bullets {
			if strings.TrimSpace(b) == "" || len(b) > 2000 {
				return nil, errInvalidResponse
			}
		}
	case *struct {
		TranslatedText string `json:"translated_text"`
		DetectedSource string `json:"detected_source"`
	}:
		if strings.TrimSpace(v.TranslatedText) == "" {
			return nil, errInvalidResponse
		}
	case *struct {
		Category   string   `json:"category"`
		Confidence *float64 `json:"confidence"`
	}:
		if !validScore(v.Confidence) || !validCategory(v.Category) {
			return nil, errInvalidResponse
		}
	case *struct {
		Items []struct {
			Task     string  `json:"task"`
			Assignee *string `json:"assignee"`
			DueDate  *string `json:"due_date"`
		} `json:"items"`
	}:
		if v.Items == nil {
			return nil, errInvalidResponse
		}
		for _, item := range v.Items {
			if strings.TrimSpace(item.Task) == "" || len(item.Task) > 2000 {
				return nil, errInvalidResponse
			}
		}
	case *struct {
		Score      *float64 `json:"score"`
		RiskLevel  string   `json:"risk_level"`
		Reasons    []string `json:"reasons"`
		Indicators []struct {
			Type     string `json:"type"`
			Evidence string `json:"evidence"`
		} `json:"indicators"`
	}:
		if !validScore(v.Score) || v.Reasons == nil || len(v.Reasons) > 20 {
			return nil, errInvalidResponse
		}
		switch v.RiskLevel {
		case "low", "medium", "high", "critical":
		default:
			return nil, errInvalidResponse
		}
	case *struct {
		Subject     string   `json:"subject"`
		Body        string   `json:"body"`
		ToneNotes   string   `json:"tone_notes"`
		Assumptions []string `json:"assumptions"`
	}:
		if strings.TrimSpace(v.Subject) == "" || len(v.Subject) > 200 || strings.ContainsAny(v.Subject, "\r\n") ||
			strings.TrimSpace(v.Body) == "" || len(v.Body) > 20000 {
			return nil, errInvalidResponse
		}
	case *struct {
		RevisedText string `json:"revised_text"`
		Changes     []struct {
			Type string `json:"type"`
			Note string `json:"note"`
		} `json:"changes"`
		Tone string `json:"tone"`
	}:
		if strings.TrimSpace(v.RevisedText) == "" || len(v.RevisedText) > 30000 {
			return nil, errInvalidResponse
		}
	case *struct {
		TaskType string `json:"task_type"`
		Result   string `json:"result"`
	}:
		if strings.TrimSpace(v.Result) == "" || len(v.Result) > 30000 {
			return nil, errInvalidResponse
		}
		switch v.TaskType {
		case "extraction", "explanation", "summary", "translation", "draft", "other":
		default:
			return nil, errInvalidResponse
		}
	default:
		return nil, errInvalidResponse
	}

	normalized, err := json.Marshal(value)
	if err != nil {
		return nil, errInvalidResponse
	}
	return sanitizePayload(normalized), nil
}

func validCategory(category string) bool {
	switch category {
	case "inbox", "work", "personal", "marketing", "finance", "support", "notifications", "spam":
		return true
	default:
		return false
	}
}

func sanitizeOutputField(s string) (string, bool) {
	if s == "" || !injectionEchoRE.MatchString(s) {
		return s, false
	}
	stripped := false
	var b strings.Builder
	for _, seg := range sentenceRE.FindAllString(s, -1) {
		if injectionEchoRE.MatchString(seg) {
			stripped = true
			continue
		}
		b.WriteString(seg)
	}
	return strings.TrimSpace(b.String()), stripped
}

func sanitizePayload(payload json.RawMessage) json.RawMessage {
	var value any
	if err := json.Unmarshal(payload, &value); err != nil {
		return payload
	}
	if !stripInjectionEchoes(&value) {
		return payload
	}
	out, err := json.Marshal(value)
	if err != nil {
		return payload
	}
	return out
}

func stripInjectionEchoes(v *any) bool {
	touched := false
	switch t := (*v).(type) {
	case map[string]any:
		for k, item := range t {
			touched = stripInjectionEchoes(&item) || touched
			t[k] = item
		}
	case []any:
		for i, item := range t {
			touched = stripInjectionEchoes(&item) || touched
			t[i] = item
		}
	case string:
		if cleaned, stripped := sanitizeOutputField(t); stripped {
			*v = cleaned
			touched = true
		}
	}
	return touched
}
