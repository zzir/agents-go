import './terminal.css';
import '@xterm/xterm/css/xterm.css';
import { forwardRef, useEffect, useImperativeHandle, useRef } from 'react';
import { Terminal, type ITheme } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebglAddon } from '@xterm/addon-webgl';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { Unicode11Addon } from '@xterm/addon-unicode11';
import { getToken } from '@/lib/api';
import { EV } from '@/lib/protocol';
import { THEME_ATTRS } from '@/theme/themes';

// xtermTheme derives the terminal theme from the live Primer tokens, ANSI
// palette included, so every theme variant reaches it.
function xtermTheme(): ITheme {
  const style = getComputedStyle(document.documentElement);
  const v = (name: string) => style.getPropertyValue(name).trim() || undefined;
  const dark = document.documentElement.getAttribute('data-color-mode') === 'dark';
  return {
    background: v('--bgColor-default'),
    foreground: v('--fgColor-default'),
    cursor: v('--fgColor-default'),
    selectionBackground: dark ? 'rgba(56,139,253,0.4)' : 'rgba(84,174,255,0.4)',
    // xterm 6 renders its own scrollbar; align it with the app-wide native
    // scrollbar colors (thumb: borderColor-muted, hover: bgColor-neutral-muted).
    scrollbarSliderBackground: v('--borderColor-muted'),
    scrollbarSliderHoverBackground: v('--bgColor-neutral-muted'),
    scrollbarSliderActiveBackground: v('--bgColor-neutral-muted'),
    black: v('--color-ansi-black'), red: v('--color-ansi-red'), green: v('--color-ansi-green'), yellow: v('--color-ansi-yellow'),
    blue: v('--color-ansi-blue'), magenta: v('--color-ansi-magenta'), cyan: v('--color-ansi-cyan'), white: v('--color-ansi-white'),
    brightBlack: v('--color-ansi-black-bright'), brightRed: v('--color-ansi-red-bright'), brightGreen: v('--color-ansi-green-bright'),
    brightYellow: v('--color-ansi-yellow-bright'), brightBlue: v('--color-ansi-blue-bright'), brightMagenta: v('--color-ansi-magenta-bright'),
    brightCyan: v('--color-ansi-cyan-bright'), brightWhite: v('--color-ansi-white-bright'),
  };
}

export type TermStatus = 'connecting' | 'connected' | 'exited' | 'error';

// TerminalViewHandle is the imperative surface the panel uses to pull the
// active tab's selection when quoting it into the chat composer.
export interface TerminalViewHandle {
  getSelection(): string;
}

interface TerminalViewProps {
  tabId: number;
  connecting: boolean;
  name: string;
  // The workspace whose container this shell opens into —
  // required by terminal.open; a bound session's terminal follows its binding.
  workspaceId: string;
  // Hidden tabs stay mounted so their session (xterm buffer + WebSocket)
  // survives tab switches; only the active tab is displayed.
  hidden: boolean;
  onStatus?: (status: TermStatus) => void;
  onSelection?: (hasSelection: boolean) => void;
}

// TerminalView hosts one interactive sandbox terminal over /ws/terminal; the
// shell's lifetime is the component's (invariant 81).
export const TerminalView = forwardRef<TerminalViewHandle, TerminalViewProps>(function TerminalView(
  { tabId, name, connecting, workspaceId, hidden, onStatus, onSelection }: TerminalViewProps,
  ref,
) {
  const mountRef = useRef<HTMLDivElement>(null);
  // Keep the latest callbacks and visibility out of the session effect's deps:
  // a re-rendered parent or a tab switch must never tear down a live shell.
  const onStatusRef = useRef(onStatus);
  onStatusRef.current = onStatus;
  const onSelectionRef = useRef(onSelection);
  onSelectionRef.current = onSelection;
  const hiddenRef = useRef(hidden);
  hiddenRef.current = hidden;
  const termRef = useRef<Terminal | null>(null);
  const webglRef = useRef<WebglAddon | null>(null);

  useImperativeHandle(ref, () => ({
    getSelection: () => termRef.current?.getSelection() ?? '',
  }), []);

  useEffect(() => {
    const mount = mountRef.current;
    if (!mount) return;
    const setStatus = (s: TermStatus) => onStatusRef.current?.(s);
    setStatus('connecting');

    const term = new Terminal({
      fontFamily: getComputedStyle(document.documentElement).getPropertyValue('--fontStack-monospace').trim() || 'monospace',
      fontSize: 13,
      scrollback: 5000,
      cursorBlink: true,
      // Unicode11Addon drives the proposed `term.unicode` API; without this
      // flag loadAddon throws at mount.
      allowProposedApi: true,
      theme: xtermTheme(),
    });
    const fit = new FitAddon();
    term.loadAddon(fit);
    // Clickable URLs and correct emoji/wide-glyph widths.
    term.loadAddon(new WebLinksAddon());
    term.loadAddon(new Unicode11Addon());
    term.unicode.activeVersion = '11';
    term.open(mount);
    termRef.current = term;
    fit.fit();

    // Track theme flips (ThemeProvider stamps <html> with the three theme attributes).
    const themeObserver = new MutationObserver(() => {
      term.options.theme = xtermTheme();
    });
    themeObserver.observe(document.documentElement, { attributes: true, attributeFilter: THEME_ATTRS });

    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const ws = new WebSocket(`${proto}//${location.host}/ws/terminal`);
    ws.binaryType = 'arraybuffer';
    let ready = false;
    let exited = false;
    let disposed = false;

    // Sync the PTY to xterm's grid, tracking the last size actually sent: that
    // (not fit's before/after) catches a grid corrected while the socket was not ready.
    let sentCols = 0;
    let sentRows = 0;
    const syncSize = () => {
      fit.fit();
      if (!ready || ws.readyState !== WebSocket.OPEN) return;
      if (term.cols === sentCols && term.rows === sentRows) return;
      sentCols = term.cols;
      sentRows = term.rows;
      ws.send(JSON.stringify({ type: EV.terminalResize, payload: { cols: term.cols, rows: term.rows } }));
    };

    ws.onopen = () => {
      ws.send(JSON.stringify({ type: EV.auth, token: getToken() }));
    };
    ws.onmessage = (e: MessageEvent) => {
      if (typeof e.data !== 'string') {
        term.write(new Uint8Array(e.data as ArrayBuffer));
        return;
      }
      let env: { type: string; payload?: unknown };
      try {
        env = JSON.parse(e.data);
      } catch {
        return;
      }
      switch (env.type) {
        case EV.authOk:
          ws.send(JSON.stringify({
            type: EV.terminalOpen,
            payload: { workspace_id: workspaceId, cols: term.cols, rows: term.rows },
          }));
          break;
        case EV.terminalReady:
          ready = true;
          setStatus('connected');
          // The open request carried the pre-connect fit, which may predate a
          // measurable renderer (a fresh tab), so recalibrate now that both
          // ends are live.
          syncSize();
          if (!hiddenRef.current) term.focus();
          break;
        case EV.terminalError: {
          const msg = (env.payload as { message?: string })?.message || 'terminal error';
          term.writeln(`\x1b[31m${msg}\x1b[0m`);
          exited = true;
          setStatus('error');
          break;
        }
        case EV.terminalExit: {
          const code = (env.payload as { code?: number })?.code;
          term.writeln(`\r\n\x1b[2m[process exited${typeof code === 'number' && code >= 0 ? ` with code ${code}` : ''}]\x1b[0m`);
          exited = true;
          setStatus('exited');
          break;
        }
      }
    };
    ws.onclose = () => {
      if (disposed || exited) return;
      // A drop before/during the session is an error; after exit the server
      // closing the socket is the expected end of the stream.
      term.writeln('\r\n\x1b[2m[disconnected]\x1b[0m');
      setStatus('error');
    };

    const encoder = new TextEncoder();
    const dataSub = term.onData(d => {
      if (ready && ws.readyState === WebSocket.OPEN) ws.send(encoder.encode(d));
    });
    const selectionSub = term.onSelectionChange(() => {
      onSelectionRef.current?.(term.hasSelection());
    });

    // Refit on any layout resize and propagate the grid to the PTY; while hidden
    // fit is a no-op (proposeDimensions undefined) and becoming visible refits.
    let resizeTimer: ReturnType<typeof setTimeout> | null = null;
    const resizeObserver = new ResizeObserver(() => {
      if (resizeTimer) clearTimeout(resizeTimer);
      resizeTimer = setTimeout(() => {
        resizeTimer = null;
        syncSize();
      }, 150);
    });
    resizeObserver.observe(mount);

    return () => {
      disposed = true;
      if (resizeTimer) clearTimeout(resizeTimer);
      resizeObserver.disconnect();
      themeObserver.disconnect();
      dataSub.dispose();
      selectionSub.dispose();
      ws.close();
      termRef.current = null;
      webglRef.current = null;
      term.dispose(); // disposes loaded addons (fit, webgl) with it
    };
  }, [workspaceId]);

  // WebGL renderer attached ONLY to the visible tab: a second live webgl addon
  // corrupts the shared glyph-atlas cell measurement (a 2-column terminal), and
  // browsers cap WebGL contexts. No GPU or a context loss falls back to DOM rendering.
  useEffect(() => {
    const term = termRef.current;
    if (!term) return;
    if (hidden) {
      webglRef.current?.dispose();
      webglRef.current = null;
      return;
    }
    if (webglRef.current) return;
    try {
      const webgl = new WebglAddon();
      webgl.onContextLoss(() => {
        webgl.dispose();
        if (webglRef.current === webgl) webglRef.current = null;
      });
      term.loadAddon(webgl);
      webglRef.current = webgl;
    } catch {
      webglRef.current = null;
    }
  }, [hidden, workspaceId]);

  return <div ref={mountRef} className="terminal-view" id={`terminal-session-${tabId}`}
    role="tabpanel" aria-label={name} aria-busy={connecting} style={hidden ? { display: 'none' } : undefined} />;
});
