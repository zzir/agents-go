import React, { useState, useEffect, useMemo, useRef, type ReactNode } from 'react';
import { Button, Dialog, NavList, Flash } from '@primer/react';
import { ChevronLeftIcon } from '@primer/octicons-react';
import type { Icon } from '@primer/octicons-react';
import { ErrorBoundary } from '@/components/ErrorBoundary';
import { ScopeFilterContext } from '@/components/ScopeFilter';
import { useExpandableDialog } from '@/components/useExpandableDialog';
import { AgentSetup } from '@/features/settings/AgentSetup';
import { ReadOnlyContext } from '@/lib/access';
import { InitialSearch } from '@/lib/panelSearch';
import { useAuthMode } from '@/lib/authMode';
import { useNarrow } from '@/lib/hooks';
import { useIsAdmin } from '@/lib/me';
import { currentViewHash, settingsHash } from '@/lib/route';
import { UnsavedContext, type UnsavedRegistry } from '@/lib/unsaved';

export interface DialogTab {
  key: string;
  label: string;
  icon: Icon;
  load: () => Promise<{ default: React.ComponentType }>;
  group?: 'agents' | 'resources' | 'server';
  // Rows carry their own scope/owner, so a member writes there too — the
  // dialog's blanket read-only applies only to the other tabs.
  scoped?: boolean;
}

// Each scoped tab has its own owner filter for team admins, initially Mine (invariant 61).
function ScopedTab({ children, targeted }: { children: ReactNode; targeted: boolean }) {
  const isAdmin = useIsAdmin();
  const team = useAuthMode() !== 'token';
  const [mine, setMine] = useState(!targeted);
  const filter = useMemo(() => (isAdmin && team ? { mine, setMine } : null), [isAdmin, team, mine]);
  return <ScopeFilterContext value={filter}>{children}</ScopeFilterContext>;
}

function TabLoadError() {
  return <Flash variant="danger">Failed to load this panel — reload the page.</Flash>;
}

// One settings hub (invariant 61), with a directory on narrow screens.
export function PanelDialog({ title, tabs, adminTabs, readOnly, activeTab, search, focusPanelOnOpen, onTabChange, edits, onClose, onStartSession }: {
  title: string;
  tabs: DialogTab[];
  adminTabs?: DialogTab[];
  readOnly: boolean;
  activeTab?: string;
  search?: { tab: string; name: string };
  focusPanelOnOpen?: boolean;
  // Returning to the phone directory clears the section in the URL.
  onTabChange: (tab: string | undefined) => void;
  edits: UnsavedRegistry;
  onClose: () => void;
  onStartSession?: (agentId: string) => void;
}) {
  const all = useMemo(() => (adminTabs ? [...tabs, ...adminTabs] : tabs), [tabs, adminTabs]);
  const narrow = useNarrow();
  const { dialogProps, expanded } = useExpandableDialog({
    title, label: 'settings', narrow,
    size: { width: 'min(96dvw, clamp(960px, 80dvw, 1120px))', height: 'min(85dvh, 1000px)' },
  });
  // Remember the return focus target only in the phone directory.
  const [lastSection, setLastSection] = useState<string>();
  const showDirectory = narrow && !activeTab;
  const selected = showDirectory ? lastSection : activeTab;
  const tab = selected && all.some(t => t.key === selected) ? selected : tabs[0].key;
  const nav = useRef<HTMLElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  const dialogTitle = dialogProps.initialFocusRef;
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
  }, [tab, showDirectory, dialogTitle]);
  const selectTab = (key: string) => {
    onTabChange(key);
    if (narrow) requestAnimationFrame(() => back.current?.focus());
  };
  // Keep-alive (invariant 51): a tab's panel is loaded on first visit and STAYS
  // mounted (hidden); the value is the component, or TabLoadError if its chunk 404'd.
  const [loaded, setLoaded] = useState<Record<string, React.ComponentType>>({});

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

  const view = currentViewHash();
  const item = (t: DialogTab) => (
    <NavList.Item
      key={t.key}
      href={settingsHash(view, t.key)}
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
  const agents = tabs.filter(t => t.group === 'agents');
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

  return (
    <Dialog
      {...dialogProps}
      className="settings-dialog"
      onClose={onClose}
      renderBody={({ children }) => (
        <Dialog.Body className="settings-body" style={{ padding: 0 }}>
          {children}
        </Dialog.Body>
      )}
    >
      <div className="settings-layout" data-expanded={expanded || undefined}>
        <NavList ref={nav} className="settings-nav" aria-label={`${title} sections`} hidden={narrow && !showDirectory}>
          {tabs.filter(t => !t.group).map(item)}
          {agents.length > 0 && group('Agent configuration', agents)}
          {resources.length > 0 && group('Resources', resources)}
          {adminTabs?.length ? group('Administration', [...server, ...adminTabs]) : server.map(item)}
        </NavList>
        {narrow && !showDirectory && (
          <div className="settings-back">
            <Button variant="invisible" leadingVisual={ChevronLeftIcon} ref={back} onClick={() => {
              setLastSection(tab);
              onTabChange(undefined);
              requestAnimationFrame(() => nav.current?.querySelector<HTMLElement>('[aria-current="page"]')?.focus());
            }}>All settings</Button>
          </div>
        )}
        <UnsavedContext value={edits}>
          <div ref={content} className="settings-content" hidden={showDirectory}>
            <AgentSetup firstSession={onStartSession && { tab: showDirectory ? undefined : tab, startSession: onStartSession }}>
              {all.map(t => {
                const Comp = loaded[t.key];
                const query = search?.tab === t.key ? search.name : '';
                if (!Comp) return null; // never visited → never mounted
                const shared = readOnly && t.key !== 'account' && !t.scoped;
                return (
                  <div key={t.key} className="settings-panel" hidden={t.key !== tab}>
                    {t.key === tab && activeTab && activeTab !== tab && <Flash variant="warning" style={{ marginBottom: 'var(--base-size-16)' }}>
                      {readOnly ? 'This section is unavailable to your account. Ask an administrator to check your access or link.'
                        : 'This settings section is unavailable on this server. Check the link or choose another section.'}
                    </Flash>}
                    <ReadOnlyContext value={shared}>
                      <ErrorBoundary resetKey={t.key}>
                        <InitialSearch value={query}>
                          {t.scoped ? <ScopedTab targeted={!!query}><Comp /></ScopedTab> : <Comp />}
                        </InitialSearch>
                      </ErrorBoundary>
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
