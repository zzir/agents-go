import { CheckboxRow } from '@/components/CheckboxRow';
import type { AuthUser } from '@/lib/api';
import './grants.css';

const labels = {
  workflows: 'Workflows', agents: 'Agents', skills: 'Skills', providers: 'Providers',
  mcp: 'MCP servers', im_definitions: 'IM definitions', im_connections: 'Slack connections',
  guardrails: 'Guardrails', memory: 'Memory files', sandboxes: 'Sandboxes',
} as const;
const actions = { list: 'List', read: 'Read', create: 'Create', update: 'Edit', delete: 'Delete' } as const;
type Action = keyof typeof actions;
type Resource = keyof typeof labels;
export type Grants = { enabled: boolean } & Partial<Record<Resource, Action[]>>;

export function toggleGrant(value: Grants, resource: Resource, action: Action, checked: boolean): Grants {
  const next = new Set(value[resource]);
  if (checked) {
    next.add(action);
    if (action === 'update' || action === 'delete') next.add('read');
    if (action === 'read' || action === 'update' || action === 'delete') next.add('list');
  } else next.delete(action);
  return { ...value, [resource]: [...next] };
}

export function GrantEditor({ user, value, onChange }: {
  user: AuthUser; value?: Grants; onChange: (next: Grants | undefined) => void;
}) {
  return <div className="workbench-grants">
    <CheckboxRow label="Workbench management" checked={!!value?.enabled}
      description="Only in your direct chats. Review each change separately. Disable before sharing or transferring this agent."
      onChange={on => onChange(on ? { enabled: true } : undefined)} />
    {value?.enabled && <>
      <div className="workbench-grants-scroll">
        <table aria-label="Management permissions">
          <thead><tr><th scope="col">Resource</th>{Object.values(actions).map(label => <th key={label} scope="col">{label}</th>)}</tr></thead>
          <tbody>{(Object.keys(labels) as Resource[]).map(key => {
            const allowed = user.capabilities?.[key] ?? [];
            if (!allowed.length) return null;
            const label = key === 'guardrails' && user.role !== 'admin' ? 'Guardrail references' : labels[key];
            return <tr key={key}><th scope="row">{label}</th>
              {(Object.keys(actions) as Action[]).map(op => <td key={op}>{allowed.includes(op)
                ? <input type="checkbox" aria-label={label + ' ' + actions[op]} checked={!!value[key]?.includes(op)}
                    onChange={e => onChange(toggleGrant(value, key, op, e.target.checked))} /> : '—'}</td>)}
            </tr>;
          })}</tbody>
        </table>
      </div>
      <p className="FormControl-caption">List shows summaries. Read opens a known ID. Changes apply only to your private configurations or authorized site settings. Select skills explicitly.</p>
      <p className="FormControl-caption">Use providers you own or shared providers controlled by an active admin. In static token mode every client shares one approval identity.</p>
    </>}
  </div>;
}
