import { expect, it, vi } from 'vitest';
vi.mock('@primer/react', () => ({}));
import { toggleGrant } from './GrantEditor';

it('suggests prerequisites and keeps each permission independently removable', () => {
  const edited = toggleGrant({ enabled: true }, 'workflows', 'update', true);
  expect(edited.workflows).toEqual(['update', 'read', 'list']);
  expect(toggleGrant(edited, 'workflows', 'list', false).workflows).toEqual(['update', 'read']);
  expect(toggleGrant({ enabled: true }, 'workflows', 'create', true).workflows).toEqual(['create']);
});
