import React, { useState, useEffect, useMemo, useRef, type ReactNode } from 'react';
import { Button, Dialog, NavList, Flash, IconButton } from '@primer/react';
import { ChevronLeftIcon, ScreenFullIcon, ScreenNormalIcon } from '@primer/octicons-react';
import type { Icon } from '@primer/octicons-react';
import { ErrorBoundary } from '@/components/ErrorBoundary';
import { ScopeFilterContext } from '@/components/ScopeFilter';
import { AgentSetup } from '@/features/settings/AgentSetup';
import { ReadOnlyContext } from '@/lib/access';
import { useAuthMode } from '@/lib/authMode';
import { useNarrow } from '@/lib/hooks';
import { useIsAdmin } from '@/lib/me';
import { currentViewHash, settingsHash } from '@/lib/route';
import { UnsavedContext } from '@/lib/unsaved';
import { useUnsavedRegistry } from '@/lib/useUnsavedRegistry';

export interface DialogTab {
  key: string;
  label: string;
  icon: Icon;
  load: () => Promise<{ default: React.ComponentType }>;
  group?: 'resources' | 'server';
  // Rows carry their own scope/owner, so a member writes there too — the
  // dialog's blanket read-only applies only to the other tabs.
  scoped?: boolean;
}

// Each scoped tab has its own owner filter for team admins, initially Mine (invariant 61).
function ScopedTab({ children }: { children: ReactNode }) {
  const isAdmin = useIsAdmin();
  const team = useAuthMode() !== 'token';
  const [mine, setMine] = useState(true);
  const filter = useMemo(() => (isAdmin && team ? { mine, setMine } : null), [isAdmin, team, mine]);
  return <ScopeFilterContext value={filter}>{children}</ScopeFilterContext>;
}

function TabLoadError() {
  return <Flash variant="danger">Failed to load this panel — reload the page.</Flash>;
}

// One settings hub (invariant 61), with a directory on narrow screens.
// Wait for the role before showing a panel so an admin never sees a read-only flash.
export function PanelDialog({ title, tabs, adminTabs, readOnly, initialTab, focusPanelOnOpen, onTabChange, onClose }: {
  title: string;
  tabs: DialogTab[];
  adminTabs?: DialogTab[];
  readOnly?: boolean | null;
  // Which tab opens selected; falls back to the first when unset or unknown.
  initialTab?: string;
  focusPanelOnOpen?: boolean;
  // The tab a person selected, for the URL to carry.
  onTabChange?: (tab: string) => void;
  onClose: () => void;
}) {
  const all = useMemo(() => (adminTabs ? [...tabs, ...adminTabs] : tabs), [tabs, adminTabs]);
  const known = !!initialTab && all.some(t => t.key === initialTab);
  const narrow = useNarrow();
  const [expanded, setExpanded] = useState(false);
  const [directory, setDirectory] = useState(narrow && !initialTab);
  const showDirectory = narrow && directory;
  const [selected, setSelected] = useState(known ? initialTab : tabs[0].key);
  const tab = all.some(t => t.key === selected) ? selected : tabs[0].key;
  const nav = useRef<HTMLElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  // Prime the focus trap with the real dialog title before the lazy panel loads.
  const dialogTitle = useRef<HTMLHeadingElement>(null);
  const content = useRef<HTMLDivElement>(null);
  const openingTab = useRef(focusPanelOnOpen && !showDirectory ? tab : null);
  useEffect(() => {
    const container = content.current;
    if (!container || openingTab.current !== tab || showDirectory) {
      openingTab.current = null;
      return;
    }
    // Panels load on demand. Some, like Memory, also fetch data before rendering a title.
    const observer = new MutationObserver(() => {
      const heading = container.querySelector<HTMLHeadingElement>('.settings-panel:not([hidden]) h2');
      if (!heading) return;
      observer.disconnect();
      openingTab.current = null;
      if (document.activeElement !== dialogTitle.current) return;
      heading.tabIndex = -1;
      heading.focus({ preventScroll: true });
    });
    observer.observe(container, { childList: true, subtree: true });
    return () => observer.disconnect();
  }, [tab, showDirectory]);
  // A later deep link to another tab selects it while the dialog stays open.
  useEffect(() => {
    if (known) { setSelected(initialTab); setDirectory(false); }
  }, [initialTab, known]);
  const selectTab = (key: string) => {
    setSelected(key);
    setDirectory(false);
    onTabChange?.(key);
    if (narrow) requestAnimationFrame(() => back.current?.focus());
  };
  // Keep-alive (invariant 51): a tab's panel is loaded on first visit and STAYS
  // mounted (hidden); the value is the component, or TabLoadError if its chunk 404'd.
  const [loaded, setLoaded] = useState<Record<string, React.ComponentType>>({});

  // The forms inside with unsaved edits, whichever tab holds them (panels
  // stay mounted): every close path asks before discarding them.
  const { registry: unsaved, guardedClose } = useUnsavedRegistry();
  const close = () => guardedClose(onClose);

  useEffect(() => {
    if (loaded[tab]) return;
    let stale = false;
    const entry = all.find(t => t.key === tab);
    if (!entry) return;
    // Never overwrite a key already loaded: a slow first-load chunk resolving
    // after a faster later click must not clobber the panel that click mounted.
    entry.load().then(mod => {
      if (!stale) setLoaded(prev => (prev[tab] ? prev : { ...prev, [tab]: mod.default }));
    }).catch(() => {
      if (!stale) setLoaded(prev => (prev[tab] ? prev : { ...prev, [tab]: TabLoadError }));
    });
    return () => { stale = true; };
  }, [tab, all, loaded]);

  const item = (t: DialogTab) => (
    <NavList.Item
      key={t.key}
      href={settingsHash(currentViewHash(), t.key)}
      aria-current={tab === t.key ? 'page' : undefined}
      onClick={event => {
        if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        event.preventDefault();
        selectTab(t.key);
      }}
    >
      <NavList.LeadingVisual><t.icon size={16} /></NavList.LeadingVisual>
      {t.label}
    </NavList.Item>
  );
  const resources = tabs.filter(t => t.group === 'resources');
  const server = tabs.filter(t => t.group === 'server');
  const group = (label: string, entries: DialogTab[]) => narrow ? (
    <NavList.Group title={label}>{entries.map(item)}</NavList.Group>
  ) : (
    <NavList.Item defaultOpen>
      <span className="settings-nav-group">{label}</span>
      <NavList.SubNav>{entries.map(item)}</NavList.SubNav>
    </NavList.Item>
  );

  // Primer's fullscreen position applies only to narrow screens.
  const desktopSize = expanded
    ? { width: '100dvw', height: '100dvh', maxWidth: 'none', maxHeight: 'none', borderRadius: 0, boxShadow: 'none' }
    : { width: 'min(96dvw, clamp(960px, 80dvw, 1120px))', height: 'min(85dvh, 1000px)' };
  return (
    <Dialog
      className="settings-dialog"
      initialFocusRef={dialogTitle}
      title={title}
      onClose={() => void close()}
      height="auto"
      position={{ narrow: 'fullscreen', regular: 'center' }}
      style={narrow ? undefined : desktopSize}
      renderHeader={({ dialogLabelId, onClose }) => (
        <Dialog.Header className="settings-header" onKeyDown={event => {
          // Escape on a header action should close Settings even with its tooltip visible.
          if (event.key !== 'Escape') return;
          event.stopPropagation();
          onClose('escape');
        }}>
          <Dialog.Title id={dialogLabelId} ref={dialogTitle} tabIndex={-1}>{title}</Dialog.Title>
          {!narrow && (
            <IconButton
              variant="invisible"
              icon={expanded ? ScreenNormalIcon : ScreenFullIcon}
              aria-label={expanded ? 'Restore settings' : 'Expand settings'}
              tooltipDirection={expanded ? 'sw' : 's'}
              onClick={() => setExpanded(value => !value)}
            />
          )}
          <Dialog.CloseButton onClose={() => onClose('close-button')} />
        </Dialog.Header>
      )}
      renderBody={({ children }) => (
        <Dialog.Body className="settings-body" style={{ padding: 0 }}>
          {children}
        </Dialog.Body>
      )}
    >
      <div className="settings-layout" data-expanded={expanded || undefined}>
        <NavList ref={nav} className="settings-nav" aria-label={`${title} sections`} hidden={narrow && !showDirectory}>
          {tabs.filter(t => !t.group).map(item)}
          {resources.length > 0 && group('Resources', resources)}
          {adminTabs?.length ? group('Administration', [...server, ...adminTabs]) : server.map(item)}
        </NavList>
        {narrow && !showDirectory && (
          <div className="settings-back">
            <Button variant="invisible" leadingVisual={ChevronLeftIcon} ref={back} onClick={() => {
              setDirectory(true);
              requestAnimationFrame(() => nav.current?.querySelector<HTMLElement>('[aria-current="page"]')?.focus());
            }}>All settings</Button>
          </div>
        )}
        <UnsavedContext value={unsaved}>
          <div ref={content} className="settings-content" hidden={showDirectory}>
            <AgentSetup>
              {readOnly !== null && all.map(t => {
                const Comp = loaded[t.key];
                if (!Comp) return null; // never visited → never mounted
                const shared = !!readOnly && t.key !== 'account' && !t.scoped;
                return (
                  <div key={t.key} className="settings-panel" hidden={t.key !== tab}>
                    <ReadOnlyContext value={shared}>
                      <ErrorBoundary resetKey={t.key}>{t.scoped ? <ScopedTab><Comp /></ScopedTab> : <Comp />}</ErrorBoundary>
                    </ReadOnlyContext>
                  </div>
                );
              })}
            </AgentSetup>
          </div>
        </UnsavedContext>
      </div>
    </Dialog>
  );
}
