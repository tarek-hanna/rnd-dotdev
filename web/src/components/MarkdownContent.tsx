import { Check, Copy } from "lucide-react";
import {
  Children,
  type ReactElement,
  type ReactNode,
  isValidElement,
  useEffect,
  useRef,
  useState,
} from "react";
import Markdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";

const SAFE_EXTERNAL_URL_RE = /^(https?:|mailto:)/i;
const SAFE_RELATIVE_URL_RE = /^(#|\/(?!\/))/;
const LANGUAGE_CLASS_RE = /language-([^\s]+)/;

function sanitizeHref(rawHref?: string): { href: string; external: boolean } | null {
  if (!rawHref) {
    return null;
  }
  const trimmed = rawHref.trim();
  if (trimmed.length === 0) {
    return null;
  }
  if (SAFE_EXTERNAL_URL_RE.test(trimmed)) {
    return { href: trimmed, external: true };
  }
  if (SAFE_RELATIVE_URL_RE.test(trimmed)) {
    return { href: trimmed, external: false };
  }
  return null;
}

function extractTextContent(node: ReactNode): string {
  if (typeof node === "string" || typeof node === "number") {
    return String(node);
  }
  if (Array.isArray(node)) {
    return node.map(extractTextContent).join("");
  }
  if (isValidElement<{ children?: ReactNode }>(node)) {
    return extractTextContent(node.props.children);
  }
  return "";
}

function extractCodeBlockInfo(children: ReactNode): { code: string; language?: string } {
  const childArray = Children.toArray(children);
  const firstChild = childArray[0];

  if (isValidElement<{ className?: string; children?: ReactNode }>(firstChild)) {
    const codeElement = firstChild as ReactElement<{ className?: string; children?: ReactNode }>;
    const match =
      typeof codeElement.props.className === "string"
        ? LANGUAGE_CLASS_RE.exec(codeElement.props.className)
        : null;
    const rawCode = extractTextContent(codeElement.props.children);
    return {
      code: rawCode.replace(/\n$/, ""),
      language: match?.[1],
    };
  }

  return {
    code: extractTextContent(children).replace(/\n$/, ""),
  };
}

function CodeBlock({ code, language }: { code: string; language?: string }) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
    };
  }, []);

  const handleCopy = async () => {
    if (typeof navigator === "undefined" || !navigator.clipboard?.writeText) {
      return;
    }
    try {
      await navigator.clipboard.writeText(code);
      setCopied(true);
      if (timerRef.current !== null) {
        window.clearTimeout(timerRef.current);
      }
      timerRef.current = window.setTimeout(() => {
        setCopied(false);
        timerRef.current = null;
      }, 1500);
    } catch {
      // Ignore clipboard permission errors in restricted contexts.
    }
  };

  return (
    <div className="my-2 overflow-hidden rounded-xl border border-zinc-800 bg-zinc-950 text-zinc-100">
      <div className="flex items-center justify-between gap-2 border-b border-zinc-800/90 bg-zinc-900/80 px-3 py-1.5 text-[11px] text-zinc-400">
        {language ? (
          <span className="font-mono font-medium text-zinc-300">{language}</span>
        ) : (
          <span />
        )}
        <button
          type="button"
          onClick={() => void handleCopy()}
          aria-label={copied ? "Code copied" : "Copy code"}
          className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 font-sans text-[11px] font-medium text-zinc-300 transition hover:bg-zinc-800 hover:text-zinc-100"
        >
          {copied ? (
            <>
              <Check className="h-3 w-3 text-emerald-400" />
              <span>Copied</span>
            </>
          ) : (
            <>
              <Copy className="h-3 w-3" />
              <span>Copy</span>
            </>
          )}
        </button>
      </div>
      <pre className="overflow-x-auto p-3 font-mono text-xs leading-relaxed text-zinc-100">
        <code>{code}</code>
      </pre>
    </div>
  );
}

function buildComponents(compact: boolean): Components {
  return {
    h1: ({ children }) => (
      <h1
        className={`mt-3 mb-1.5 font-semibold tracking-tight first:mt-0 ${
          compact ? "text-xs" : "text-base"
        }`}
      >
        {children}
      </h1>
    ),
    h2: ({ children }) => (
      <h2
        className={`mt-3 mb-1.5 font-semibold tracking-tight first:mt-0 ${
          compact ? "text-xs" : "text-[15px]"
        }`}
      >
        {children}
      </h2>
    ),
    h3: ({ children }) => (
      <h3 className={`mt-2.5 mb-1 font-semibold first:mt-0 ${compact ? "text-xs" : "text-sm"}`}>
        {children}
      </h3>
    ),
    h4: ({ children }) => (
      <h4
        className={`mt-2 mb-1 font-semibold first:mt-0 ${compact ? "text-[11px]" : "text-xs uppercase tracking-wide text-zinc-600 dark:text-zinc-300"}`}
      >
        {children}
      </h4>
    ),
    p: ({ children }) => <p className="my-1.5 leading-relaxed first:mt-0 last:mb-0">{children}</p>,
    ul: ({ children }) => (
      <ul className="my-1.5 list-disc space-y-1 pl-5 first:mt-0 last:mb-0">{children}</ul>
    ),
    ol: ({ children }) => (
      <ol className="my-1.5 list-decimal space-y-1 pl-5 first:mt-0 last:mb-0">{children}</ol>
    ),
    li: ({ children }) => <li className="leading-relaxed">{children}</li>,
    blockquote: ({ children }) => (
      <blockquote className="my-2 border-l-2 border-zinc-300 pl-3 text-zinc-600 italic first:mt-0 last:mb-0 dark:border-zinc-700 dark:text-zinc-400">
        {children}
      </blockquote>
    ),
    hr: () => <hr className="my-3 border-zinc-200 dark:border-zinc-800" />,
    strong: ({ children }) => <strong className="font-semibold">{children}</strong>,
    em: ({ children }) => <em className="italic">{children}</em>,
    del: ({ children }) => <del className="line-through opacity-80">{children}</del>,
    pre: ({ children }) => {
      const { code, language } = extractCodeBlockInfo(children);
      return <CodeBlock code={code} language={language} />;
    },
    code: ({ children }) => (
      <code className="rounded-md border border-zinc-200/80 bg-zinc-200/60 px-1.5 py-0.5 font-mono text-[0.85em] text-zinc-800 dark:border-zinc-700/80 dark:bg-zinc-800/80 dark:text-zinc-200">
        {children}
      </code>
    ),
    table: ({ children }) => (
      <div className="my-2 overflow-x-auto rounded-lg border border-zinc-200 dark:border-zinc-800">
        <table className="w-full border-collapse text-left text-xs">{children}</table>
      </div>
    ),
    thead: ({ children }) => (
      <thead className="bg-zinc-100/80 dark:bg-zinc-900/90">{children}</thead>
    ),
    tbody: ({ children }) => (
      <tbody className="divide-y divide-zinc-200 dark:divide-zinc-800">{children}</tbody>
    ),
    tr: ({ children }) => (
      <tr className="border-b border-zinc-200 last:border-b-0 dark:border-zinc-800">{children}</tr>
    ),
    th: ({ children }) => (
      <th className="px-2.5 py-1.5 font-semibold text-zinc-700 dark:text-zinc-200">{children}</th>
    ),
    td: ({ children }) => (
      <td className="px-2.5 py-1.5 text-zinc-700 dark:text-zinc-300">{children}</td>
    ),
    a: ({ href, children }) => {
      const safe = sanitizeHref(href);
      if (!safe) {
        return <span>{children}</span>;
      }
      if (safe.external) {
        return (
          <a
            href={safe.href}
            target="_blank"
            rel="noopener noreferrer"
            className="text-sky-600 underline decoration-sky-600/40 underline-offset-2 hover:text-sky-500 dark:text-sky-400 dark:decoration-sky-400/40 dark:hover:text-sky-300"
          >
            {children}
          </a>
        );
      }
      return (
        <a
          href={safe.href}
          className="text-sky-600 underline decoration-sky-600/40 underline-offset-2 hover:text-sky-500 dark:text-sky-400 dark:decoration-sky-400/40 dark:hover:text-sky-300"
        >
          {children}
        </a>
      );
    },
  };
}

const DEFAULT_COMPONENTS = buildComponents(false);
const COMPACT_COMPONENTS = buildComponents(true);

export interface MarkdownContentProps {
  text: string;
  compact?: boolean;
  className?: string;
}

export function MarkdownContent({ text, compact = false, className }: MarkdownContentProps) {
  return (
    <div className={`min-w-0 break-words ${compact ? "text-xs" : ""} ${className ?? ""}`}>
      <Markdown
        remarkPlugins={[remarkGfm]}
        components={compact ? COMPACT_COMPONENTS : DEFAULT_COMPONENTS}
      >
        {text}
      </Markdown>
    </div>
  );
}
