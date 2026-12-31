// Streaming Markdown uses the lite renderer. Settled text runs through a worker,
// then the main thread sanitizes and caches the HTML.
import { useState, useEffect } from 'react';
import DOMPurify from 'dompurify';
import katexUrl from 'katex/dist/katex.min.css?url';
import { loadStylesheet } from './stylesheet';
import { renderLiteCore } from './markdownShared';

const SANITIZE_OPTS = { ADD_TAGS: ['math-inline'], ADD_ATTR: ['data-code', 'aria-label'] };

const MD_CACHE_MAX = 500;
const mdCache = new Map<string, string>();

function lruGet(key: string): string | undefined {
  const hit = mdCache.get(key);
  if (hit !== undefined) {
    mdCache.delete(key);
    mdCache.set(key, hit);
  }
  return hit;
}

function lruSet(key: string, value: string): void {
  if (mdCache.size >= MD_CACHE_MAX) {
    const first = mdCache.keys().next().value;
    if (first !== undefined) mdCache.delete(first);
  }
  mdCache.set(key, value);
}

// Streaming path: synchronous and cheap (no highlighting, no math).
export function renderMarkdownLite(text: string): string {
  if (!text) return '';
  return DOMPurify.sanitize(renderLiteCore(text), SANITIZE_OPTS);
}

// Apply conversation-specific labels after sanitization. Names stay text,
// never Markdown, HTML, link destinations or part of the shared HTML cache.
export function displayMarkdownText(root: HTMLElement, display: (text: string) => string) {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  const originals = new Map<Text, string>();
  while (walker.nextNode()) {
    const node = walker.currentNode as Text;
    if (!/[:@]/.test(node.data) || node.parentElement?.closest('pre, code, a, button, .katex, math, svg')) continue;
    originals.set(node, node.data);
  }
  // A new lookup may resolve previously unknown IDs. Always start from the
  // original, but leave equal text alone: even an identical write loses a selection.
  function update(lookup?: (text: string) => string) {
    for (const [node, text] of originals) {
      const next = lookup ? lookup(text) : text;
      if (node.data !== next) node.data = next;
    }
  }
  update(display);
  return update;
}

let worker: Worker | null = null;
let workerBroken = false;
let seq = 0;
const inflight = new Map<number, (rawHtml: string) => void>();

function ensureWorker(): Worker | null {
  if (workerBroken) return null;
  if (worker) return worker;
  try {
    worker = new Worker(new URL('./markdown.worker.ts', import.meta.url), { type: 'module' });
    worker.onmessage = (e: MessageEvent<{ id: number; html: string }>) => {
      const cb = inflight.get(e.data.id);
      if (cb) {
        inflight.delete(e.data.id);
        cb(e.data.html);
      }
    };
    worker.onerror = () => {
      // Fall back to lite rendering permanently; resolve anything in flight.
      workerBroken = true;
      const cbs = Array.from(inflight.values());
      inflight.clear();
      worker?.terminate();
      worker = null;
      for (const cb of cbs) cb('');
    };
  } catch {
    workerBroken = true;
    worker = null;
  }
  return worker;
}

export function useHighlightedJSON(text?: string): string {
  return useHighlightedCode(text, 'json');
}

export function useHighlightedCode(text?: string, language?: string): string {
  const [result, setResult] = useState<{ text: string; language: string; html: string }>();
  useEffect(() => {
    if (!text || !language) return;
    const w = ensureWorker();
    if (!w) return;
    const id = ++seq;
    inflight.set(id, raw => {
      if (!raw) return;
      const clean = DOMPurify.sanitize(raw, {
        ALLOWED_TAGS: ['span'], ALLOWED_ATTR: ['class'], RETURN_DOM: true,
      });
      // Especially at approval time, highlighting must never change the command.
      if (clean?.textContent === text) setResult({ text, language, html: clean.innerHTML });
    });
    w.postMessage({ id, text, language });
    return () => { inflight.delete(id); };
  }, [text, language]);
  return result && result.text === text && result.language === language ? result.html : '';
}

let katexCssLoaded = false;

export function useAsyncMarkdown(text: string): string {
  const [html, setHtml] = useState<string>(() => (text ? lruGet(text) ?? '' : ''));
  useEffect(() => {
    if (!text) { setHtml(''); return; }
    const hit = lruGet(text);
    if (hit !== undefined) { setHtml(hit); return; }

    let cancelled = false;
    async function finish(raw: string) {
      const clean = raw ? DOMPurify.sanitize(raw, SANITIZE_OPTS) : renderMarkdownLite(text);
      if (!katexCssLoaded && clean.includes('class="katex')) {
        // Keep the source readable until the fraction bars and other layout rules are ready.
        setHtml(renderMarkdownLite(text));
        katexCssLoaded = await loadStylesheet(katexUrl);
        if (cancelled || !katexCssLoaded) return;
      }
      lruSet(text, clean);
      setHtml(clean);
    }

    const w = ensureWorker();
    if (!w) { void finish(''); return; }
    const id = ++seq;
    inflight.set(id, finish);
    w.postMessage({ id, text });
    return () => { cancelled = true; inflight.delete(id); };
  }, [text]);
  return html;
}

export function sanitizeSVG(svg: string): string {
  const clean = DOMPurify.sanitize(svg, { USE_PROFILES: { svg: true, svgFilters: true }, ADD_TAGS: ['foreignObject'] });
  return normalizeMermaidFontSize(clean);
}

function normalizeMermaidFontSize(svg: string): string {
  return svg.replace(/\bstyle="([^"]*)"/g, (_m: string, styles: string) => {
    const cleaned = styles.replace(/\bfont-size:\s*(?!14px)[^;"]+(;?\s*)/g, '');
    return cleaned ? `style="${cleaned}"` : '';
  });
}

interface MermaidSegment {
  type: 'md' | 'mermaid';
  text: string;
}

export function splitMermaidBlocks(text: string): MermaidSegment[] {
  const re = /^```mermaid\s*\n([\s\S]*?)^```\s*$/gm;
  const segments: MermaidSegment[] = [];
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text)) !== null) {
    if (m.index > last) segments.push({ type: 'md', text: text.slice(last, m.index) });
    segments.push({ type: 'mermaid', text: m[1].trim() });
    last = m.index + m[0].length;
  }
  if (last < text.length) segments.push({ type: 'md', text: text.slice(last) });
  return segments.length ? segments : [{ type: 'md', text }];
}
