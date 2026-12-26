import { IconButton } from '@primer/react';
import { CommentDiscussionIcon } from '@primer/octicons-react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { useApi } from '@/lib/hooks';
import { IMEntry } from './IMEntry';

vi.mock('@primer/react', () => ({ IconButton: vi.fn(() => null) }));
let role = 'admin';
vi.mock('@/lib/me', () => ({ useMe: () => ({ me: { role } }) }));
vi.mock('@/lib/hooks', () => ({ useApi: vi.fn(() => ({ data: { disconnected: 1, awaiting: 2, memory_pending: 1 } })) }));

it('offers definitions to members without accessing connection status', () => {
  role = 'member';
  vi.mocked(useApi).mockClear();
  const html = renderToStaticMarkup(<IMEntry selected onOpen={vi.fn()} />);
  expect(vi.mocked(IconButton).mock.lastCall![0]['aria-label']).toBe('IM');
  expect(html).not.toContain('im-count');
  expect(useApi).not.toHaveBeenCalled();
});

it('keeps IM a standard sidebar action on and off the IM page', () => {
  role = 'admin';
  const onOpen = vi.fn();
  for (const selected of [false, true]) {
    const html = renderToStaticMarkup(<IMEntry selected={selected} onOpen={onOpen} />);
    const props = vi.mocked(IconButton).mock.lastCall![0];
    expect(props.icon).toBe(CommentDiscussionIcon);
    expect(props['aria-label']).toBe('IM');
    expect(props.variant).toBe('invisible');
    expect(props.size ?? 'medium').toBe('medium');
    expect(props['aria-pressed']).toBeUndefined();
    expect(props['aria-current']).toBe(selected ? 'page' : undefined);
    expect(props.onClick).toBe(onOpen);
    expect(props.description).toContain('1 disconnected, 2 awaiting approval, 1 memory proposal');
    expect(html).toContain('>4</span>');
  }
});
