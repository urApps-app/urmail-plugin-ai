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
        render: () => <SettingsTabPanel ctx={ctx} />,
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
