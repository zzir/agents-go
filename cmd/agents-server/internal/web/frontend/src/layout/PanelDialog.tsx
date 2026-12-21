import React, { useState, useEffect, useMemo, useRef, type ReactNode } from 'react';
import { Button, Dialog, NavList, Flash } from '@primer/react';
import { ChevronLeftIcon, LockIcon } from '@primer/octicons-react';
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
  group?: 'resources' | 'site';
  // Rows carry their own scope/owner, so a member writes there too — the
  // dialog's blanket read-only applies only to the other tabs.
  scoped?: boolean;
}

// A scoped tab is ONE list, an admin's widened by its own "Mine | All" filter,
// opening on Mine and absent in token mode (invariant 61).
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
export function PanelDialog({ title, tabs, adminTabs, readOnly, initialTab, onTabChange, onClose }: {
  title: string;
  tabs: DialogTab[];
  adminTabs?: DialogTab[];
  readOnly?: boolean | null;
  // Which tab opens selected; falls back to the first when unset or unknown.
  initialTab?: string;
  // The tab a person selected, for the URL to carry.
  onTabChange?: (tab: string) => void;
  onClose: () => void;
}) {
  const all = useMemo(() => (adminTabs ? [...tabs, ...adminTabs] : tabs), [tabs, adminTabs]);
  const known = !!initialTab && all.some(t => t.key === initialTab);
  const narrow = useNarrow();
  const [directory, setDirectory] = useState(narrow && !initialTab);
  const showDirectory = narrow && directory;
  const [selected, setSelected] = useState(known ? initialTab : tabs[0].key);
  const tab = all.some(t => t.key === selected) ? selected : tabs[0].key;
  const nav = useRef<HTMLElement>(null);
  const back = useRef<HTMLButtonElement>(null);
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
  const site = tabs.filter(t => t.group === 'site');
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
      title={title}
      onClose={() => void close()}
      height="auto"
      position={{ narrow: 'fullscreen', regular: 'center' }}
      // Both sides scale with the viewport and cap, so the dialog stays a
      // landscape box on a large screen; the width cap is the nav plus 1100px
      // content plus margins.
      style={narrow ? undefined : { width: 'min(96dvw, clamp(960px, 80dvw, 1360px))', height: 'min(85dvh, 1000px)' }}
      renderBody={({ children }) => (
        <Dialog.Body className="settings-body" style={{ padding: 0 }}>
          {children}
        </Dialog.Body>
      )}
    >
      <div className="settings-layout">
        <NavList ref={nav} className="settings-nav" aria-label={`${title} sections`} hidden={narrow && !showDirectory}>
          {tabs.filter(t => !t.group).map(item)}
          {!narrow && resources.length > 0 && <NavList.Divider />}
          {resources.length > 0 && group('Resources', resources)}
          {!narrow && resources.length > 0 && <NavList.Divider />}
          {adminTabs?.length ? group('Administration', [...site, ...adminTabs]) : site.map(item)}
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
          <div className="settings-content" hidden={showDirectory}>
            <AgentSetup>
              {readOnly !== null && all.map(t => {
                const Comp = loaded[t.key];
                if (!Comp) return null; // never visited → never mounted
                const shared = !!readOnly && t.key !== 'account' && !t.scoped;
                return (
                  <div key={t.key} className="settings-panel" hidden={t.key !== tab}>
                    {shared && t.group !== 'site' && (
                      <Flash variant="default" className="settings-readonly-note">
                        <span style={{ display: 'inline-flex', alignItems: 'center', gap: 8 }}>
                          <LockIcon size={16} />
                          Read-only. Shared configuration is managed by admins; you can use all of it in your own sessions.
                        </span>
                      </Flash>
                    )}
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
