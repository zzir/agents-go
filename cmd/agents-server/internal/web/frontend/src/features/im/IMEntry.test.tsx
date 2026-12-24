import { IconButton } from '@primer/react';
import { CommentDiscussionIcon } from '@primer/octicons-react';
import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { IMEntry } from './IMEntry';

vi.mock('@primer/react', () => ({ IconButton: vi.fn(() => null) }));
vi.mock('@/lib/hooks', () => ({ useApi: () => ({ data: { disconnected: 1, awaiting: 2 } }) }));

it('keeps IM a standard sidebar action on and off the IM page', () => {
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
    expect(props.description).toContain('1 disconnected, 2 awaiting approval');
    expect(html).toContain('>3</span>');
  }
});
