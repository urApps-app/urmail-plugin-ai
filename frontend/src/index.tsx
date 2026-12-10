import React from "react";
import type { UrMailPluginContext } from "@urmail/sdk";
import {
  AiAppPanel,
  ComposeToolbarButton,
  CommandPaletteActions,
  HomeWidgetCard,
  MessageSafetyBanner,
  NotesToolbarButton,
  ReadingSidebarPanel,
  SettingsTabPanel,
  TaskItemAction,
} from "./components";

const cleanups: Array<() => void> = [];

export default {
  id: "urmail-ai",
  register(ctx: UrMailPluginContext) {
    if (typeof document !== "undefined" && document.documentElement.lang) {
      void ctx.i18n.load(document.documentElement.lang);
    }

    cleanups.push(
      ctx.hooks.addFilter("theme.config.plugins", (config: Record<string, unknown> = {}) => {
        const tokens = (config.tokens ?? {}) as Record<string, Record<string, string>>;
        return {
          ...config,
          tokens: {
            ...tokens,
            light: {
              "--um-ext-urmail-ai-accent": "#6366f1",
              "--um-ext-urmail-ai-surface": "#f8fafc",
              "--um-ext-urmail-ai-sidebar-width": "18rem",
              ...(tokens.light ?? {}),
            },
            dark: {
              "--um-ext-urmail-ai-accent": "#818cf8",
              "--um-ext-urmail-ai-surface": "#1e293b",
              "--um-ext-urmail-ai-sidebar-width": "18rem",
              ...(tokens.dark ?? {}),
            },
          },
        };
      }),

      ctx.regions.register("workspace.mail.reading.sidebar", {
        id: "urmail-ai-reading-sidebar",
        priority: 20,
        when: (regionCtx) => Boolean(regionCtx.message),
        render: (regionCtx) => <ReadingSidebarPanel ctx={ctx} regionCtx={regionCtx} />,
      }),

      ctx.regions.register("workspace.mail.message.banner", {
        id: "urmail-ai-message-banner",
        priority: 20,
        when: (regionCtx) => Boolean(regionCtx.uid),
        render: (regionCtx) => <MessageSafetyBanner ctx={ctx} regionCtx={regionCtx} />,
      }),

      ctx.regions.register("workspace.mail.compose.toolbar", {
        id: "urmail-ai-compose-toolbar",
        priority: 20,
        render: (regionCtx) => <ComposeToolbarButton ctx={ctx} regionCtx={regionCtx} />,
      }),

      ctx.regions.register("workspace.notes.editor.toolbar", {
        id: "urmail-ai-notes-toolbar",
        priority: 20,
        when: (regionCtx) => Boolean(regionCtx.note_id || regionCtx.note),
        render: (regionCtx) => <NotesToolbarButton ctx={ctx} regionCtx={regionCtx} />,
      }),

      ctx.regions.register("workspace.tasks.item.actions", {
        id: "urmail-ai-task-action",
        priority: 20,
        when: (regionCtx) => Boolean(regionCtx.task),
        render: (regionCtx) => <TaskItemAction ctx={ctx} regionCtx={regionCtx} />,
      }),

      ctx.regions.register("workspace.home.widgets", {
        id: "urmail-ai-home-widget",
        priority: 20,
        render: () => <HomeWidgetCard ctx={ctx} />,
      }),

      ctx.regions.register("workspace.settings.tabs", {
        id: "urmail-ai-settings-tab",
        priority: 20,
        when: (regionCtx) => !regionCtx?.pluginId || regionCtx.pluginId === "urmail-ai",
        render: () => <SettingsTabPanel ctx={ctx} />,
      }),

      ctx.regions.register("workspace.shell.nav", {
        id: "urmail-ai-nav",
        priority: 20,
        render: (regionCtx) => {
          const isExpanded = Boolean(regionCtx?.isExpanded);
          const label = ctx.i18n.t("plugin.urmail-ai.name", "AI Assistant");
          const isActive =
            typeof window !== "undefined" &&
            window.location.pathname.startsWith("/workspace/apps/urmail-ai");
          const onClick = () => {
            ctx.router.navigate("/workspace/apps/urmail-ai");
            if (typeof regionCtx?.onNavigate === "function") {
              (regionCtx.onNavigate as () => void)();
            }
          };
          return (
            <button
              type="button"
              onClick={onClick}
              aria-label={label}
              title={label}
              data-testid="urmail-ai-nav-item"
              className={
                isExpanded
                  ? [
                      "flex w-full items-center gap-2.5 rounded-md px-2.5 py-1.5 text-xs font-medium transition-colors",
                      isActive
                        ? "bg-accent text-accent-foreground shadow-sm"
                        : "text-muted-foreground hover:bg-muted hover:text-foreground",
                    ].join(" ")
                  : [
                      "flex h-9 w-9 items-center justify-center rounded-md transition-colors",
                      isActive
                        ? "bg-accent text-accent-foreground shadow-sm"
                        : "text-muted-foreground hover:bg-muted hover:text-foreground",
                    ].join(" ")
              }
            >
              <svg
                xmlns="http://www.w3.org/2000/svg"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth={2}
                strokeLinecap="round"
                strokeLinejoin="round"
                className="h-4 w-4 shrink-0"
                aria-hidden="true"
              >
                <path d="M9.937 15.5A2 2 0 0 0 8.5 14.063l-6.135-1.582a.5.5 0 0 1 0-.962L8.5 9.936A2 2 0 0 0 9.937 8.5l1.582-6.135a.5.5 0 0 1 .963 0L14.063 8.5A2 2 0 0 0 15.5 9.937l6.135 1.581a.5.5 0 0 1 0 .964L15.5 14.063a2 2 0 0 0-1.437 1.437l-1.582 6.135a.5.5 0 0 1-.963 0z" />
              </svg>
              {isExpanded && <span className="truncate">{label}</span>}
            </button>
          );
        },
      }),

      ctx.regions.register("workspace.command.actions", {
        id: "urmail-ai-command-actions",
        priority: 20,
        render: (regionCtx) => <CommandPaletteActions ctx={ctx} regionCtx={regionCtx} />,
      }),

      ctx.regions.register("workspace.app.urmail-ai", {
        id: "urmail-ai-app",
        priority: 20,
        render: () => <AiAppPanel ctx={ctx} />,
      }),
    );

    return () => {
      while (cleanups.length > 0) {
        const fn = cleanups.pop();
        fn?.();
      }
    };
  },

  deactivate() {
    while (cleanups.length > 0) {
      const fn = cleanups.pop();
      fn?.();
    }
  },
};
