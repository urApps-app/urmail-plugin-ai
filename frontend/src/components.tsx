import React, { useEffect, useState } from "react";
import type { UrMailPluginContext } from "@urmail/sdk";
import { Badge, Button, Card, CardContent, CardHeader, CardTitle, Input } from "@urmail/ui";

const RPC_BASE = "/api/v1/mailbox/plugins/urmail-ai/rpc";

interface AssistResultObject {
  summary?: string;
  bullets?: string[];
  draft?: string;
  reply?: string;
  translated_text?: string;
  text?: string;
  content?: string;
  risk_level?: string;
  reasons?: string[];
  reason?: string;
  items?: Array<{ task?: string }>;
}

interface AssistResponse {
  result?: string | AssistResultObject;
  content?: string;
  text?: string;
  summary?: string;
  risk_level?: string;
  reasons?: string[];
  reason?: string;
  error?: string;
}

interface WidgetData {
  configured?: boolean;
  provider?: string;
  model?: string;
  calls_today?: number;
  daily_call_limit?: number;
}

interface SettingsData {
  use_custom?: boolean;
  provider?: string;
  endpoint?: string;
  model?: string;
  byok_mode?: string;
  cloud_consented?: boolean;
  cloud_consent_required?: boolean;
}

interface SettingsEnvelope extends SettingsData {
  ai?: SettingsData;
}

function extractText(res: AssistResponse | null | undefined): string {
  if (!res) return "";
  const r = res.result;
  if (typeof r === "string") return r;
  if (r && typeof r === "object") {
    if (typeof r.draft === "string" && r.draft) return r.draft;
    if (typeof r.reply === "string" && r.reply) return r.reply;
    if (typeof r.translated_text === "string" && r.translated_text) return r.translated_text;
    if (typeof r.summary === "string" && r.summary) return r.summary;
    if (Array.isArray(r.bullets) && r.bullets.length > 0) return r.bullets.map((b) => `• ${b}`).join("\n");
    if (Array.isArray(r.reasons) && r.reasons.length > 0) {
      const prefix = r.risk_level ? `[${r.risk_level}] ` : "";
      return prefix + r.reasons.join("; ");
    }
    if (Array.isArray(r.items) && r.items.length > 0) {
      return r.items.map((it) => `• ${it.task ?? ""}`).filter((s) => s.length > 2).join("\n");
    }
    if (typeof r.content === "string" && r.content) return r.content;
    if (typeof r.text === "string" && r.text) return r.text;
    return JSON.stringify(r, null, 2);
  }
  return res.content || res.text || res.summary || "";
}

export function ReadingSidebarPanel({
  ctx,
  regionCtx,
}: {
  ctx: UrMailPluginContext;
  regionCtx: Record<string, unknown>;
}) {
  const [loading, setLoading] = useState(false);
  const [output, setOutput] = useState("");
  const [error, setError] = useState("");
  const [instruction, setInstruction] = useState("");

  const subject = String(regionCtx.subject ?? "");
  const from = String(regionCtx.from ?? "");
  const body = String(regionCtx.body ?? "");

  async function runAssist(mode: string, customPrompt?: string) {
    setLoading(true);
    setError("");
    try {
      const res = await ctx.api.post<AssistResponse>(`${RPC_BASE}/assist`, {
        operation: mode,
        subject,
        from,
        body,
        instruction: customPrompt || instruction || undefined,
      });
      setOutput(extractText(res));
    } catch (err) {
      setError(err instanceof Error ? err.message : ctx.i18n.t("plugin.urmail_ai.ui.error", "Error"));
    } finally {
      setLoading(false);
    }
  }

  return (
    <Card className="border-[var(--um-border)] bg-[var(--um-surface)]">
      <CardHeader className="pb-2">
        <CardTitle className="text-sm font-medium flex items-center justify-between">
          <span>{ctx.i18n.t("plugin.ai.slot.message_toolbar_title", "AI Mail Assistant")}</span>
          <Badge variant="outline" className="text-[10px]">AI</Badge>
        </CardTitle>
      </CardHeader>
      <CardContent className="space-y-2 text-xs">
        <div className="flex flex-wrap gap-1.5">
          <Button size="sm" variant="outline" disabled={loading} onClick={() => void runAssist("summarize")}>
            {ctx.i18n.t("plugin.urmail_ai.ui.summarize", "Summarize")}
          </Button>
          <Button size="sm" variant="outline" disabled={loading} onClick={() => void runAssist("draft_reply")}>
            {ctx.i18n.t("plugin.urmail_ai.ui.draft_reply", "Draft Reply")}
          </Button>
          <Button size="sm" variant="outline" disabled={loading} onClick={() => void runAssist("phishing")}>
            {ctx.i18n.t("plugin.urmail_ai.ui.phishing_check", "Phishing Check")}
          </Button>
        </div>
        <div className="flex gap-1.5">
          <Input
            value={instruction}
            onChange={(e) => setInstruction(e.target.value)}
            placeholder={ctx.i18n.t("plugin.urmail_ai.ui.instruction_placeholder", "Write a polite follow-up...")}
            className="h-7 text-xs"
          />
          <Button size="sm" disabled={loading || !instruction.trim()} onClick={() => void runAssist("custom")}>
            {ctx.i18n.t("plugin.urmail_ai.ui.generate", "Generate")}
          </Button>
        </div>
        {loading && <div className="text-[var(--um-ink-secondary)]">{ctx.i18n.t("plugin.urmail_ai.ui.running", "Running...")}</div>}
        {error && <div className="text-red-500">{error}</div>}
        {output && (
          <div className="rounded border border-[var(--um-border)] bg-[var(--um-ground)] p-2 whitespace-pre-wrap">
            {output}
          </div>
        )}
      </CardContent>
    </Card>
  );
}

export function MessageSafetyBanner({
  ctx,
  regionCtx,
}: {
  ctx: UrMailPluginContext;
  regionCtx: Record<string, unknown>;
}) {
  const [risk, setRisk] = useState<{ risk_level?: string; summary?: string; reasons?: string[] } | null>(null);
  const folder = String(regionCtx.folder ?? "");
  const uid = Number(regionCtx.uid ?? 0);
  const message = regionCtx.message as { uid_validity?: number } | undefined;
  const uidValidity = Number(regionCtx.uid_validity ?? message?.uid_validity ?? 0);

  useEffect(() => {
    if (!folder || !uid || !uidValidity) return;
    let active = true;
    const qs = new URLSearchParams({
      folder,
      uid: String(uid),
      uid_validity: String(uidValidity),
    });
    ctx.api
      .get<{ phishing?: { risk_level?: string; summary?: string; reasons?: string[] } }>(`${RPC_BASE}/phishing?${qs.toString()}`)
      .then((res) => {
        if (active && res?.phishing?.risk_level) {
          setRisk(res.phishing);
        }
      })
      .catch(() => {
        // Ignore missing cached phishing status
      });
    return () => {
      active = false;
    };
  }, [ctx, folder, uid, uidValidity]);

  if (!risk?.risk_level) return null;

  const isWarning = risk.risk_level === "high" || risk.risk_level === "critical" || risk.risk_level === "medium";
  if (!isWarning) return null;

  const detail = risk.summary || (Array.isArray(risk.reasons) ? risk.reasons.join("; ") : "");

  return (
    <div className="mb-2 rounded-md border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs">
      <div className="font-medium">
        {ctx.i18n.t("plugin.ai.slot.message_banner_title", "AI Phishing Analysis")} ({risk.risk_level})
      </div>
      {detail && <div className="mt-0.5 text-[var(--um-ink-secondary)]">{detail}</div>}
    </div>
  );
}

export function ComposeToolbarButton({
  ctx,
  regionCtx,
}: {
  ctx: UrMailPluginContext;
  regionCtx: Record<string, unknown>;
}) {
  const [busy, setBusy] = useState(false);

  async function handleDraft() {
    setBusy(true);
    try {
      const draft = (regionCtx.draft ?? {}) as { subject?: string; body?: string };
      const res = await ctx.api.post<AssistResponse>(`${RPC_BASE}/assist`, {
        operation: "draft_new",
        subject: draft.subject ?? "",
        body: draft.body ?? "",
      });
      const text = extractText(res);
      if (text && typeof regionCtx.appendBody === "function") {
        (regionCtx.appendBody as (t: string) => void)(text);
      }
    } catch {
      // The toolbar has no error surface; leave the draft untouched.
    } finally {
      setBusy(false);
    }
  }

  return (
    <Button type="button" size="sm" variant="outline" disabled={busy} onClick={() => void handleDraft()} className="h-8 text-xs">
      {busy
        ? ctx.i18n.t("plugin.urmail_ai.ui.running", "Running...")
        : ctx.i18n.t("plugin.ai.slot.compose_toolbar", "AI Draft")}
    </Button>
  );
}

export function NotesToolbarButton({
  ctx,
  regionCtx,
}: {
  ctx: UrMailPluginContext;
  regionCtx: Record<string, unknown>;
}) {
  const [busy, setBusy] = useState(false);
  const note = (regionCtx.note ?? {}) as { title?: string; content?: string };

  async function handleSummarizeNote() {
    setBusy(true);
    try {
      await ctx.api.post(`${RPC_BASE}/assist`, {
        operation: "summarize_note",
        subject: String(regionCtx.title ?? note.title ?? ""),
        body: String(note.content ?? ""),
      });
    } finally {
      setBusy(false);
    }
  }

  return (
    <Button type="button" size="sm" variant="outline" disabled={busy} onClick={() => void handleSummarizeNote()} className="h-8 text-xs">
      {ctx.i18n.t("plugin.urmail_ai.ui.summarize", "Summarize")}
    </Button>
  );
}

export function TaskItemAction({
  ctx,
  regionCtx,
}: {
  ctx: UrMailPluginContext;
  regionCtx: Record<string, unknown>;
}) {
  const [busy, setBusy] = useState(false);
  const task = (regionCtx.task ?? {}) as { title?: string; description?: string };

  async function handleBreakdown() {
    setBusy(true);
    try {
      await ctx.api.post(`${RPC_BASE}/assist`, {
        operation: "breakdown_task",
        subject: String(task.title ?? ""),
        body: String(task.description ?? ""),
      });
    } finally {
      setBusy(false);
    }
  }

  return (
    <Button type="button" size="sm" variant="ghost" disabled={busy} onClick={() => void handleBreakdown()} className="h-7 px-2 text-xs">
      {ctx.i18n.t("plugin.urmail_ai.ui.generate", "AI")}
    </Button>
  );
}

export function HomeWidgetCard({ ctx }: { ctx: UrMailPluginContext }) {
  const [data, setData] = useState<WidgetData | null>(null);
  const [prompt, setPrompt] = useState("");
  const [reply, setReply] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    let active = true;
    ctx.api
      .get<WidgetData>(`${RPC_BASE}/widget`)
      .then((res) => {
        if (active) setData(res);
      })
      .catch(() => {
        // Fail open on widget load
      });
    return () => {
      active = false;
    };
  }, [ctx]);

  async function handleQuickPrompt(e: React.FormEvent) {
    e.preventDefault();
    if (!prompt.trim()) return;
    setBusy(true);
    try {
      const res = await ctx.api.post<AssistResponse>(`${RPC_BASE}/assist`, {
        operation: "draft_new",
        instruction: prompt.trim(),
      });
      setReply(extractText(res));
    } catch (err) {
      setReply(err instanceof Error ? err.message : ctx.i18n.t("plugin.urmail_ai.ui.error", "Error"));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card className="border-[var(--um-border)] bg-[var(--um-surface)]">
      <CardHeader className="pb-2 flex flex-row items-center justify-between">
        <CardTitle className="text-sm font-medium">
          {ctx.i18n.t("plugin.urmail-ai.widget.title", "AI Assistant")}
        </CardTitle>
        {data?.model && <Badge variant="secondary">{data.model}</Badge>}
      </CardHeader>
      <CardContent className="space-y-3 text-xs">
        <div className="flex items-center justify-between text-[var(--um-ink-secondary)]">
          <span>{ctx.i18n.t("plugin.urmail-ai.widget.quota_subtitle", "Today's AI calls")}</span>
          <span>
            {data?.daily_call_limit
              ? `${data.calls_today ?? 0} / ${data.daily_call_limit}`
              : `${data?.calls_today ?? 0}`}
          </span>
        </div>
        <form onSubmit={(e) => void handleQuickPrompt(e)} className="flex gap-1.5">
          <Input
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            placeholder={ctx.i18n.t("plugin.urmail_ai.ui.quick_prompt_placeholder", "Draft an email, summarize an idea...")}
            className="h-8 text-xs"
          />
          <Button type="submit" size="sm" disabled={busy || !prompt.trim()}>
            {ctx.i18n.t("plugin.urmail_ai.ui.generate", "Generate")}
          </Button>
        </form>
        {reply && (
          <div className="rounded border border-[var(--um-border)] bg-[var(--um-ground)] p-2 whitespace-pre-wrap">
            {reply}
          </div>
        )}
        <div className="flex gap-2">
          <Button type="button" size="sm" variant="outline" onClick={() => ctx.router.navigate("/workspace/mail")}>
            {ctx.i18n.t("plugin.urmail-ai.widget.action.open_mail", "Open Mail")}
          </Button>
          <Button type="button" size="sm" variant="ghost" onClick={() => ctx.router.navigate("/workspace/settings?tab=plugin:urmail-ai")}>
            {ctx.i18n.t("plugin.urmail-ai.widget.action.settings", "AI Settings")}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}

export function SettingsTabPanel({ ctx }: { ctx: UrMailPluginContext }) {
  const [settings, setSettings] = useState<SettingsData>({});
  const [apiKey, setApiKey] = useState("");
  const [saving, setSaving] = useState(false);
  const [status, setStatus] = useState("");

  useEffect(() => {
    let active = true;
    ctx.api
      .get<SettingsEnvelope>(`${RPC_BASE}/settings`)
      .then((res) => {
        if (active && res) {
          const base = res.ai ?? res;
          setSettings({
            ...base,
            cloud_consented: res.cloud_consented ?? base.cloud_consented,
            cloud_consent_required: res.cloud_consent_required ?? base.cloud_consent_required,
          });
        }
      })
      .catch(() => {
        // Ignore initial load error
      });
    return () => {
      active = false;
    };
  }, [ctx]);

  async function save(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setStatus("");
    try {
      await ctx.api.request(`${RPC_BASE}/settings`, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          use_custom: Boolean(settings.use_custom),
          provider: settings.provider || "openai",
          endpoint: settings.endpoint || "https://api.openai.com/v1",
          model: settings.model || "gpt-4o-mini",
          ...(apiKey ? { api_key: apiKey } : {}),
        }),
      });
      setApiKey("");
      setStatus(ctx.i18n.t("plugin.urmail_ai.settings_saved", "AI settings saved"));
    } catch (err) {
      setStatus(err instanceof Error ? err.message : ctx.i18n.t("plugin.urmail_ai.ui.error", "Error"));
    } finally {
      setSaving(false);
    }
  }

  async function grantConsent() {
    try {
      await ctx.api.post(`${RPC_BASE}/consent`, { allow_cloud: true });
      setSettings((prev) => ({ ...prev, cloud_consented: true, cloud_consent_required: false }));
      setStatus(ctx.i18n.t("plugin.urmail_ai.consent_recorded", "Cloud AI consent recorded"));
    } catch (err) {
      setStatus(err instanceof Error ? err.message : ctx.i18n.t("plugin.urmail_ai.ui.error", "Error"));
    }
  }

  return (
    <Card className="border-[var(--um-border)]">
      <CardHeader>
        <CardTitle className="text-base">
          {ctx.i18n.t("plugin.ai.slot.settings_nav_title", "AI Assistant & BYOK Settings")}
        </CardTitle>
      </CardHeader>
      <CardContent>
        <form onSubmit={(e) => void save(e)} className="space-y-3 text-sm max-w-lg">
          {settings.cloud_consent_required && !settings.cloud_consented && (
            <div className="rounded border border-amber-500/40 bg-amber-500/10 p-3 text-xs space-y-2">
              <p>{ctx.i18n.t("plugin.urmail_ai.ui.consent_banner", "Cloud AI consent is required before sending requests to a cloud provider.")}</p>
              <Button type="button" size="sm" variant="outline" onClick={() => void grantConsent()}>
                {ctx.i18n.t("plugin.urmail_ai.ui.allow_cloud_ai", "Allow Cloud AI")}
              </Button>
            </div>
          )}
          <label className="flex items-center gap-2 text-xs">
            <input
              type="checkbox"
              checked={Boolean(settings.use_custom)}
              onChange={(e) => setSettings((s) => ({ ...s, use_custom: e.target.checked }))}
            />
            <span>{ctx.i18n.t("plugin.urmail_ai.ui.use_custom_label", "Use custom personal API key (BYOK)")}</span>
          </label>
          <div className="space-y-1">
            <div className="text-xs font-medium">{ctx.i18n.t("plugin.urmail_ai.ui.endpoint_label", "Endpoint")}</div>
            <Input
              value={settings.endpoint ?? ""}
              onChange={(e) => setSettings((s) => ({ ...s, endpoint: e.target.value }))}
              placeholder="https://api.openai.com/v1"
            />
          </div>
          <div className="space-y-1">
            <div className="text-xs font-medium">{ctx.i18n.t("plugin.urmail_ai.ui.model_label", "Model")}</div>
            <Input
              value={settings.model ?? ""}
              onChange={(e) => setSettings((s) => ({ ...s, model: e.target.value }))}
              placeholder="gpt-4o-mini"
            />
          </div>
          <div className="space-y-1">
            <div className="text-xs font-medium">{ctx.i18n.t("plugin.urmail_ai.ui.apikey_label", "API Key (leave blank to keep existing)")}</div>
            <Input
              type="password"
              value={apiKey}
              onChange={(e) => setApiKey(e.target.value)}
              placeholder="sk-..."
            />
          </div>
          <div className="flex items-center gap-3">
            <Button type="submit" size="sm" disabled={saving}>
              {saving
                ? ctx.i18n.t("plugin.urmail_ai.ui.saving", "Saving...")
                : ctx.i18n.t("plugin.urmail_ai.ui.save_settings", "Save Settings")}
            </Button>
            {status && <span className="text-xs text-[var(--um-ink-secondary)]">{status}</span>}
          </div>
        </form>
      </CardContent>
    </Card>
  );
}

export function CommandPaletteActions({
  ctx,
  regionCtx,
}: {
  ctx: UrMailPluginContext;
  regionCtx: Record<string, unknown>;
}) {
  const query = String(regionCtx.query ?? "").trim().toLowerCase();
  const close = typeof regionCtx.close === "function" ? (regionCtx.close as () => void) : () => {};

  const actions = [
    {
      id: "ai-compose",
      label: ctx.i18n.t("plugin.urmail-ai.command.compose_assistant", "AI Compose Assistant"),
      keywords: "ai compose draft write",
      route: "/workspace/mail",
    },
    {
      id: "ai-settings",
      label: ctx.i18n.t("plugin.urmail-ai.command.settings", "AI Assistant Settings"),
      keywords: "ai settings byok",
      route: "/workspace/settings?tab=plugin:urmail-ai",
    },
  ].filter((a) => !query || a.label.toLowerCase().includes(query) || a.keywords.includes(query));

  if (actions.length === 0) return null;

  return (
    <div className="space-y-1 pt-1 border-t border-[var(--um-border)]">
      {actions.map((item) => (
        <button
          key={item.id}
          type="button"
          className="w-full text-left px-2.5 py-1.5 rounded text-xs hover:bg-[var(--um-row-hover)]"
          onClick={() => {
            close();
            ctx.router.navigate(item.route);
          }}
        >
          {item.label}
        </button>
      ))}
    </div>
  );
}

export function AiAppPanel({ ctx }: { ctx: UrMailPluginContext }) {
  const [data, setData] = useState<WidgetData | null>(null);

  useEffect(() => {
    let active = true;
    ctx.api
      .get<WidgetData>(`${RPC_BASE}/widget`)
      .then((res) => {
        if (active) setData(res);
      })
      .catch(() => {
        // Ignore initial widget load error
      });
    return () => {
      active = false;
    };
  }, [ctx]);

  return (
    <div className="space-y-6 p-4 md:p-6 max-w-4xl">
      <Card className="border-[var(--um-border)] bg-[var(--um-surface)]">
        <CardHeader className="flex flex-row items-start justify-between gap-4">
          <div className="space-y-1">
            <CardTitle className="text-lg">
              {ctx.i18n.t("plugin.ai.slot.app_title", "AI Workspace Assistant")}
            </CardTitle>
            <p className="text-sm text-[var(--um-ink-secondary)]">
              {ctx.i18n.t(
                "plugin.urmail-ai.description",
                "Privacy-first AI assistant for email reading, writing, and phishing analysis.",
              )}
            </p>
          </div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => ctx.router.navigate("/workspace/mail")}
          >
            {ctx.i18n.t("plugin.urmail-ai.widget.action.open_mail", "Open Mail")}
          </Button>
        </CardHeader>
        <CardContent className="space-y-4 text-sm">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div className="rounded-md border border-[var(--um-border)] bg-[var(--um-ground)] p-3">
              <div className="text-xs text-[var(--um-ink-secondary)]">
                {ctx.i18n.t("plugin.urmail_ai.ui.active_provider_model", "Active Provider / Model")}
              </div>
              <div className="mt-1 font-medium">
                {data?.provider || data?.model
                  ? `${data?.provider ?? "openai"} · ${data?.model ?? "default"}`
                  : ctx.i18n.t("plugin.urmail_ai.ui.unconfigured", "Unconfigured")}
              </div>
            </div>
            <div className="rounded-md border border-[var(--um-border)] bg-[var(--um-ground)] p-3">
              <div className="text-xs text-[var(--um-ink-secondary)]">
                {ctx.i18n.t("plugin.urmail-ai.widget.quota_subtitle", "Today's AI calls")}
              </div>
              <div className="mt-1 font-medium">
                {data?.daily_call_limit
                  ? `${data.calls_today ?? 0} / ${data.daily_call_limit}`
                  : `${data?.calls_today ?? 0}`}
              </div>
            </div>
          </div>
          <div className="flex flex-wrap gap-2">
            <Badge variant="secondary">
              {ctx.i18n.t("plugin.urmail-ai.widget.item.summarize", "Reading & Summarize")}
            </Badge>
            <Badge variant="secondary">
              {ctx.i18n.t("plugin.urmail-ai.widget.item.draft", "Writing & Drafts")}
            </Badge>
            <Badge variant="secondary">
              {ctx.i18n.t("plugin.urmail-ai.widget.item.phishing", "Phishing Analysis")}
            </Badge>
          </div>
        </CardContent>
      </Card>

      <SettingsTabPanel ctx={ctx} />
    </div>
  );
}
