import { useEffect, useMemo } from 'react';
import { ActionList } from '@primer/react';
import { PlusIcon, SparkleIcon, WorkflowIcon, type Icon } from '@primer/octicons-react';
import { api } from '@/lib/api';
import type { WorkflowPick } from '@/lib/drafts';
import { useApi } from '@/lib/hooks';

// WORKFLOW_COMMAND leads a message that starts a workflow instead of a turn:
// "/workflow <name> <brief…>", the name as the hub lists it.
export const WORKFLOW_COMMAND = /^\/workflow(?=\s|$)[ \t]*/;
export const NEW_SKILL_COMMAND = /^\/new_skill(?=\s|$)\s*/;

// SLASH_PREFIX matches a composer holding nothing but the start of a command
// ("/", "/wo"), which is when the commands are offered; a space closes the
// offer.
const SLASH_PREFIX = /^\/(\S*)$/;

// A SlashCommand is one thing the composer can be told to do with a leading
// slash: what to type, and how the offer describes it.
export interface SlashCommand {
  id: string;
  workflow?: WorkflowPick;
  // What the composer holds once picked (the command and a trailing space);
  // trimmed, the row's label.
  insert: string;
  description: string;
  icon: Icon;
  // What the typed prefix is matched against ("workflow build").
  match: string;
}

// Only a name followed by whitespace or the end of the command is a complete match.
export function matchesWorkflowName(spec: string, name: string): boolean {
  return spec.slice(0, name.length).toLowerCase() === name.toLowerCase() &&
    (spec.length === name.length || /\s/.test(spec.charAt(name.length)));
}

// A menu pick fixes the boundary between name and brief, even when a longer name also fits.
export function resolveWorkflow(spec: string, rows: { revision?: string; id?: string; name?: string; scope?: string; owner_id?: string }[], pick?: WorkflowPick) {
  const matches = rows.filter(w => w.id && w.name && matchesWorkflowName(spec, w.name));
  if (!pick && matches.length > 1) throw new Error('Several workflows match. Pick one from the /workflow menu before adding your brief.');
  const match = pick ? matches.find(w => w.id === pick.id && w.name === pick.name) : matches[0];
  if (!match?.id || !match.name) {
    if (pick) throw new Error('The selected workflow changed or was removed. Pick a workflow again.');
    throw new Error('No matching workflow. Type /workflow to see available workflows.');
  }
  return { revision: match.revision, id: match.id, name: match.name, brief: spec.slice(match.name.length).trim() };
}

// slashQuery is the command prefix the composer holds, or null when it holds
// anything else.
export function slashQuery(text: string): string | null {
  const m = SLASH_PREFIX.exec(text);
  return m ? m[1].toLowerCase() : null;
}

// The server returns the same names and selection used by read_skill.
// Fetch on opening the menu, so an agent switch never reuses another list.
export function useSlashCommands(agentId?: string): SlashCommand[] {
  const { data: workflows } = useApi(api.workflows.list, [], 'workflows');
  const { data: catalog } = useApi(async () => ({
    agentId, skills: agentId ? await api.agents.skills(agentId) : [],
  }), [agentId]);
  return useMemo<SlashCommand[]>(() => [
    {
      id: 'new_skill', insert: '/new_skill ', match: 'new_skill', icon: PlusIcon,
      description: 'Create a private skill, optionally from a request and recent chat',
    },
    ...(workflows || []).flatMap(({ id, name, scope, description }) => id && name ? [{
      id: 'workflow:' + id, workflow: { id, name }, insert: `/workflow ${name} `, match: 'workflow ' + name.toLowerCase(), icon: WorkflowIcon,
      description: [scope === 'global' ? 'Global' : 'Private', id.slice(0, 8), description].filter(Boolean).join(' · '),
    }] : []),
    ...(agentId && catalog?.agentId === agentId ? catalog.skills : []).map(sk => ({
      id: 'skill:' + sk.id, insert: sk.command + ' ', match: (sk.command.slice(1) + ' ' + sk.name).toLowerCase(), icon: SparkleIcon,
      description: sk.description,
    })),
  ], [agentId, catalog, workflows]);
}

// matchCommands narrows the commands to the typed prefix: an empty query offers
// all, otherwise those whose match string contains it ("/w" and "/build" both
// reach "workflow build").
export function matchCommands(commands: SlashCommand[], query: string): SlashCommand[] {
  return query ? commands.filter(c => c.match.includes(query)) : commands;
}

// slashOptionID is the DOM id of the i-th offered command, for the composer's
// aria-activedescendant.
export function slashOptionID(i: number): string { return 'slash-command-' + i; }

// SlashCommandPopup offers the commands while a slash prefix is typed: a panel pinned
// above the composer's box by CSS (not an overlay), scrolling past its cap. It never
// takes focus — the composer forwards arrow/Enter/Escape and owns activeIndex.
export function SlashCommandPopup({ open, commands, activeIndex, onPick }: {
  open: boolean;
  commands: SlashCommand[];
  activeIndex: number;
  onPick: (cmd: SlashCommand) => void;
}) {
  const shown = open && commands.length > 0;
  // Keep the highlighted row inside the panel's own scroll (scrollIntoView
  // would nudge every ancestor).
  useEffect(() => {
    if (!shown) return;
    const row = document.getElementById(slashOptionID(activeIndex));
    const panel = row?.closest('.slash-popup');
    if (!row || !panel) return;
    const r = row.getBoundingClientRect();
    const p = panel.getBoundingClientRect();
    if (r.top < p.top) panel.scrollTop -= p.top - r.top;
    else if (r.bottom > p.bottom) panel.scrollTop += r.bottom - p.bottom;
  }, [shown, activeIndex]);
  if (!shown) return null;
  return (
    <div className="slash-popup" role="listbox" aria-label="Commands" id="slash-commands">
      {(['Commands', 'Skills'] as const).map(group => {
        const rows = commands.map((c, i) => ({ c, i })).filter(({ c }) => c.id.startsWith('skill:') === (group === 'Skills'));
        if (!rows.length) return null;
        return (
          <div key={group} role="group" aria-label={group}>
            <div className="slash-group">{group}</div>
            <ActionList role="presentation">
              {rows.map(({ c, i }) => (
                <ActionList.Item key={c.id} id={slashOptionID(i)} active={i === activeIndex} role="option" aria-selected={i === activeIndex}
                  onSelect={() => onPick(c)} onMouseDown={e => e.preventDefault()}>
                  <ActionList.LeadingVisual><c.icon size={16} /></ActionList.LeadingVisual>
                  <span title={c.insert.trim()}>{c.insert.trim()}</span>
                  <ActionList.Description variant={c.workflow ? 'block' : 'inline'} className={c.workflow ? 'list-clip' : 'slash-hint'} truncate>
                    {c.description}
                  </ActionList.Description>
                </ActionList.Item>
              ))}
            </ActionList>
          </div>
        );
      })}
    </div>
  );
}
