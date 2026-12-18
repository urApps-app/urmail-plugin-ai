package aiapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// TaskRequest and TaskResponse use the ai.task@1 wire contract.
type TaskRequest struct {
	Contract  string          `json:"contract"`
	ID        string          `json:"id"`
	Operation string          `json:"operation"`
	RequestID string          `json:"request_id"`
	MailboxID int64           `json:"mailbox_id"`
	Payload   json.RawMessage `json:"payload"`
}

type TaskResponse struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

type taskResolution struct {
	LocalizedSummary bool   `json:"localized_summary,omitempty"`
	Locality         string `json:"locality"`
	Payer            string `json:"payer"`
	ConfigRevision   string `json:"config_revision"`
	MaxTokens        int64  `json:"max_tokens"`
	MaxCostMicros    int64  `json:"max_cost_micros"`
	CostKnown        bool   `json:"cost_known"`
}

type taskReceipt struct {
	Status     string          `json:"status"`
	Result     json.RawMessage `json:"result,omitempty"`
	Tokens     int64           `json:"tokens"`
	CostMicros int64           `json:"cost_micros"`
}

var taskOperations = map[string]string{"summary@1": "summarize", "translate@1": "translate", "risk@1": "phishing", "classify@1": "classify", "draft@1": "draft_new", "improve@1": "polish"}

func taskSuccess(data any) TaskResponse { return TaskResponse{OK: true, Data: data} }

func (p *WASMPlugin) HandleTask(ctx context.Context, req TaskRequest) (response TaskResponse) {
	defer func() {
		if recover() != nil {
			p.logPanic("on_ai_task")
			response = TaskResponse{Error: "AI_TASK_FAILED"}
		}
	}()
	op := taskOperations[req.ID]
	if req.Contract != "ai.task@1" || req.MailboxID <= 0 || op == "" {
		return TaskResponse{Error: "INVALID_AI_TASK"}
	}
	if req.Operation == "resolve" {
		var in struct {
			InputBytes int `json:"input_bytes"`
		}
		if json.Unmarshal(req.Payload, &in) != nil || in.InputBytes <= 0 || in.InputBytes > 1<<20 {
			return TaskResponse{Error: "INVALID_INPUT"}
		}
		_, res, _, err := p.resolveTask(ctx, req.MailboxID, op, in.InputBytes)
		if err != nil {
			return TaskResponse{Error: "AI_CONFIGURATION_UNAVAILABLE"}
		}
		return taskSuccess(res)
	}
	if req.Operation != "execute" && req.Operation != "reconcile" || req.RequestID == "" || len(req.RequestID) > 128 {
		return TaskResponse{Error: "INVALID_AI_TASK"}
	}
	keyHash := sha256.Sum256([]byte(req.ID + "\x00" + req.RequestID))
	key := fmt.Sprintf("secret:task:%d:%x", req.MailboxID, keyHash)
	p.taskMu.Lock()
	defer p.taskMu.Unlock()
	raw, found, err := p.plat.KVGet(ctx, key)
	if err != nil {
		return TaskResponse{Error: "RECEIPT_UNAVAILABLE"}
	}
	if req.Operation == "reconcile" {
		var meta struct {
			Acknowledged bool `json:"acknowledged"`
		}
		_ = json.Unmarshal(req.Payload, &meta)
		if meta.Acknowledged {
			if found {
				var receipt taskReceipt
				if json.Unmarshal(raw, &receipt) != nil {
					return TaskResponse{Error: "RECEIPT_UNAVAILABLE"}
				}
				// Acknowledgement erases content, preserving the terminal status and usage.
				receipt.Result = nil
				if err := p.saveTaskReceipt(ctx, key, receipt); err != nil {
					return TaskResponse{Error: "RECEIPT_UNAVAILABLE"}
				}
			}
			return taskSuccess(map[string]bool{"acknowledged": true})
		}
	}
	if found {
		var receipt taskReceipt
		if json.Unmarshal(raw, &receipt) != nil {
			return TaskResponse{Error: "RECEIPT_UNAVAILABLE"}
		}
		return taskSuccess(receipt)
	}
	// Missing evidence is ambiguous after a timeout or receipt expiry.
	if req.Operation == "reconcile" {
		return taskSuccess(taskReceipt{Status: "uncertain"})
	}
	var body struct {
		Resolution taskResolution  `json:"resolution"`
		Input      json.RawMessage `json:"input"`
	}
	if json.Unmarshal(req.Payload, &body) != nil {
		return taskSuccess(taskReceipt{Status: "released"})
	}
	var input operationInput
	if json.Unmarshal(body.Input, &input) != nil {
		return taskSuccess(taskReceipt{Status: "released"})
	}
	cfg, res, rate, err := p.resolveTask(ctx, req.MailboxID, op, len(body.Input))
	// Older hosts omit optional capability flags when echoing a resolution.
	if input.TargetLanguage == "" {
		body.Resolution.LocalizedSummary = res.LocalizedSummary
	}
	if err != nil || res != body.Resolution {
		return taskSuccess(taskReceipt{Status: "released"})
	}
	input.Operation = op
	completion, _, err := buildPromptRequest(p.plat, input)
	if err != nil {
		return taskSuccess(taskReceipt{Status: "released"})
	}
	// Persist an uncertain marker before any external request. A timeout may
	// arrive after upstream accepted it. Reconciliation never repeats the call.
	receipt := taskReceipt{Status: "uncertain"}
	if err = p.saveTaskReceipt(ctx, key, receipt); err != nil {
		return TaskResponse{Error: "RECEIPT_UNAVAILABLE"}
	}
	output, err := completeWithProvider(ctx, p.plat, cfg, completion)
	if errors.Is(err, errProviderUnauth) || errors.Is(err, errProviderRateLimit) ||
		errors.Is(err, errInvalidRequest) || errors.Is(err, errProviderDisabled) {
		receipt.Status = "released"
	} else if err == nil {
		validated, e := validateOperationOutput(op, output.Content)
		if e == nil && output.TotalTokens >= 0 && int64(output.TotalTokens) <= res.MaxTokens {
			receipt = taskReceipt{Status: "completed", Result: validated, Tokens: int64(output.TotalTokens)}
			if receipt.Tokens == 0 {
				receipt.Tokens = res.MaxTokens
			} // The upstream omitted usage. Charge the disclosed upper bound.
			receipt.CostMicros = taskCost(receipt.Tokens, rate)
		} else if res.Payer == "personal" {
			// Personal BYOK does not hold company budget; release invalid model output so the user can retry.
			receipt.Status = "released"
		}
	}
	if err = p.saveTaskReceipt(ctx, key, receipt); err != nil {
		return TaskResponse{Error: "RECEIPT_UNAVAILABLE"}
	}
	return taskSuccess(receipt)
}

func (p *WASMPlugin) saveTaskReceipt(ctx context.Context, key string, r taskReceipt) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	// The core stores the durable member result. This encrypted copy exists
	// only to recover a lost acknowledgement and expires independently.
	return p.plat.KVPut(ctx, key, b, 86400)
}

func taskCost(tokens int64, rate *int64) int64 {
	if rate == nil {
		return 0
	}
	return (tokens**rate + 999) / 1000
}

func (p *WASMPlugin) resolveTask(ctx context.Context, mailbox int64, op string, size int) (providerConfig, taskResolution, *int64, error) {
	// Reload on both phases so a configuration change cannot redirect a call.
	p.InvalidateConfig()
	cfg, err := p.loadConfig(ctx)
	if err != nil {
		return providerConfig{}, taskResolution{}, nil, errProviderDisabled
	}
	selected := providerConfig{
		Kind:            cfg.Provider,
		Endpoint:        cfg.Endpoint,
		AzureAPIVersion: cfg.AzureAPIVersion,
		Model:           cfg.Model,
		APIKey:          cfg.APIKey,
	}
	r := taskResolution{Locality: "cloud", Payer: "company"}
	rate := cfg.CostMicrosPerThousandTokens
	if rate != nil && (*rate < 0 || *rate > 1_000_000_000) {
		return selected, r, nil, errInvalidRequest
	}
	user, has, err := p.getUserConfig(ctx, mailbox)
	if err != nil {
		return selected, r, nil, err
	}
	if has && user.UseCustom {
		if cfg.PersonalBYOKMode == "disabled" || validateBYOKGovernance(cfg, user.Endpoint) != nil {
			return selected, r, nil, errProviderDisabled
		}
		selected = providerConfig{
			Kind:            user.Provider,
			Endpoint:        user.Endpoint,
			AzureAPIVersion: user.AzureAPIVersion,
			Model:           user.Model,
			APIKey:          user.APIKey,
		}
		r.Payer = "personal"
		rate = nil
	}
	if !isKnownProvider(selected.Kind) {
		return selected, r, nil, errInvalidRequest
	}
	// Only operator-approved private origins can receive content without cloud consent.
	isLocal, err := validateEndpointPolicy(cfg, selected.Endpoint)
	if err != nil {
		return selected, r, nil, errProviderDisabled
	}
	if isLocal {
		r.Locality = "local"
	}
	outputCeiling := int64(8192)
	if isReasoningBudgetModel(selected.Kind, selected.Model) {
		outputCeiling = 32768
	}
	r.MaxTokens = int64(size) + outputCeiling
	r.CostKnown = rate != nil
	r.MaxCostMicros = taskCost(r.MaxTokens, rate)
	data, _ := json.Marshal([]any{selected, r.Locality, r.Payer, rate, op})
	digest := sha256.Sum256(data)
	r.LocalizedSummary = op == "summarize"
	if r.LocalizedSummary {
		// A rollback between resolve and execute must not cache the wrong language.
		digest = sha256.Sum256(append(data, []byte("summary-v4")...))
	}
	r.ConfigRevision = hex.EncodeToString(digest[:])
	return selected, r, rate, nil
}
