import fs from "node:fs";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath, pathToFileURL } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const projectRoot = path.resolve(__dirname, "..");

const RUNTIME_EXPORTS = {
  react: [
    "Children",
    "Component",
    "Fragment",
    "Profiler",
    "PureComponent",
    "StrictMode",
    "Suspense",
    "cloneElement",
    "createContext",
    "createElement",
    "createRef",
    "forwardRef",
    "isValidElement",
    "lazy",
    "memo",
    "startTransition",
    "useCallback",
    "useContext",
    "useDebugValue",
    "useDeferredValue",
    "useEffect",
    "useId",
    "useImperativeHandle",
    "useInsertionEffect",
    "useLayoutEffect",
    "useMemo",
    "useReducer",
    "useRef",
    "useState",
    "useSyncExternalStore",
    "useTransition",
    "version",
  ],
  "react-dom": ["createPortal", "flushSync", "version"],
  "react/jsx-runtime": ["Fragment", "jsx", "jsxs", "jsxDEV"],
  "@urmail/sdk": [
    "createPluginContext",
    "createThemeContext",
    "RegionRegistry",
    "defaultRegionRegistry",
    "registerRegionItem",
    "resolveTemplate",
    "setActiveTheme",
    "getActiveTheme",
    "subscribeActiveTheme",
    "isWorkspaceRoute",
    "loadWorkspaceExtensions",
    "getUrmailRuntime",
    "initRuntimeBridge",
    "registerExtensionDeactivator",
    "unloadExtension",
    "MailAppProvider",
    "useMailboxes",
    "useMessageList",
    "useMessageReader",
    "useMailComposer",
    "useCalendarEvents",
    "useContacts",
    "useTasks",
    "useNotes",
  ],
  "@urmail/sdk/apps": [
    "MailAppProvider",
    "useMailboxes",
    "useMessageList",
    "useMessageReader",
    "useMailComposer",
    "useCalendarEvents",
    "useContacts",
    "useTasks",
    "useNotes",
  ],
  "@urmail/hooks": [
    "HookRegistry",
    "defaultHookRegistry",
    "HookRegistryProvider",
    "useFilteredValue",
    "useHookRegistry",
  ],
  "@urmail/ui": [
    "Badge",
    "Button",
    "Card",
    "CardAction",
    "CardContent",
    "CardDescription",
    "CardFooter",
    "CardHeader",
    "CardTitle",
    "Checkbox",
    "DateTimePicker",
    "Dialog",
    "DialogClose",
    "DialogContent",
    "DialogDescription",
    "DialogFooter",
    "DialogHeader",
    "DialogOverlay",
    "DialogPortal",
    "DialogTitle",
    "DialogTrigger",
    "DropdownMenu",
    "DropdownMenuCheckboxItem",
    "DropdownMenuContent",
    "DropdownMenuGroup",
    "DropdownMenuItem",
    "DropdownMenuLabel",
    "DropdownMenuPortal",
    "DropdownMenuRadioGroup",
    "DropdownMenuRadioItem",
    "DropdownMenuSeparator",
    "DropdownMenuShortcut",
    "DropdownMenuSub",
    "DropdownMenuSubContent",
    "DropdownMenuSubTrigger",
    "DropdownMenuTrigger",
    "EmptyState",
    "ExtensionErrorBoundary",
    "Input",
    "NoticeDialog",
    "Region",
    "Select",
    "SelectContent",
    "SelectGroup",
    "SelectItem",
    "SelectLabel",
    "SelectScrollDownButton",
    "SelectScrollUpButton",
    "SelectSeparator",
    "SelectTrigger",
    "SelectValue",
    "Sheet",
    "SheetClose",
    "SheetContent",
    "SheetDescription",
    "SheetFooter",
    "SheetHeader",
    "SheetTitle",
    "SheetTrigger",
    "Skeleton",
    "Switch",
    "Table",
    "TableBody",
    "TableCaption",
    "TableCell",
    "TableFooter",
    "TableHead",
    "TableHeader",
    "TableRow",
    "Toast",
    "ToastProvider",
    "Tooltip",
    "TooltipContent",
    "TooltipProvider",
    "TooltipTrigger",
    "toast",
    "useToast",
  ],
  "@urmail/i18n": [
    "FALLBACK_LOCALE",
    "I18nProvider",
    "LOCALE_STORAGE_KEY",
    "useI18nLocale",
    "adaptCatalogue",
    "clearTextdomainCache",
    "getCachedTextdomain",
    "loadTextdomain",
    "resolveTextdomainUrl",
    "useExtensionTranslation",
  ],
};

const EXTERNAL_IDS = new Set(Object.keys(RUNTIME_EXPORTS));

async function loadEsbuild() {
  const candidates = [
    path.resolve(__dirname, "node_modules/esbuild/lib/main.js"),
    path.resolve(projectRoot, "node_modules/esbuild/lib/main.js"),
    path.resolve(projectRoot, "../../urmail/web/node_modules/esbuild/lib/main.js"),
  ];
  for (const candidate of candidates) {
    if (fs.existsSync(candidate)) {
      const mod = await import(pathToFileURL(candidate).href);
      return mod.default ?? mod;
    }
  }
  const require = createRequire(import.meta.url);
  return require("esbuild");
}

const urmailRuntimeExternalsPlugin = {
  name: "urmail-runtime-externals",
  setup(build) {
    build.onResolve({ filter: /.*/ }, (args) => {
      if (EXTERNAL_IDS.has(args.path)) {
        return { path: args.path, namespace: "urmail-runtime-externals" };
      }
      return null;
    });

    build.onLoad({ filter: /.*/, namespace: "urmail-runtime-externals" }, (args) => {
      const id = args.path;
      const namedExports = RUNTIME_EXPORTS[id] ?? [];
      const lines = [
        `const mod = (globalThis.__URMAIL_RUNTIME__ ?? {})[${JSON.stringify(id)}] ?? {};`,
        `export default mod.default ?? mod;`,
      ];
      if (namedExports.length > 0) {
        lines.push(`export const { ${namedExports.join(", ")} } = mod;`);
      }
      return {
        contents: lines.join("\n"),
        loader: "js",
      };
    });
  },
};

const esbuild = await loadEsbuild();

fs.mkdirSync(path.resolve(projectRoot, "dist"), { recursive: true });

await esbuild.build({
  entryPoints: [path.resolve(__dirname, "src/index.tsx")],
  bundle: true,
  format: "esm",
  outfile: path.resolve(projectRoot, "dist/index.mjs"),
  jsx: "automatic",
  minify: true,
  plugins: [urmailRuntimeExternalsPlugin],
});
