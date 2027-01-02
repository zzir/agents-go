import { expect, it, vi } from 'vitest';
vi.mock('@primer/react', () => ({}));
import { toggleGrant } from './GrantEditor';

it('suggests prerequisites and keeps each permission independently removable', () => {
  const edited = toggleGrant({ enabled: true }, 'workflows', 'update', true);
  expect(edited.workflows).toEqual(['update', 'read', 'list']);
  const withoutList = toggleGrant(edited, 'workflows', 'list', false);
  expect(withoutList.workflows).toEqual(['update', 'read']);
  expect(toggleGrant(withoutList, 'workflows', 'create', true).workflows).toEqual(['update', 'read', 'create']);
  expect(toggleGrant({ enabled: true }, 'workflows', 'create', true).workflows).toEqual(['create']);
});
