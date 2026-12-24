// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { InlineMeta } from './InlineMeta';

describe('InlineMeta', () => {
  it('omits absent fields before joining and keeps zero and user punctuation intact', () => {
    const host = document.createElement('div');
    host.innerHTML = renderToStaticMarkup(
      <InlineMeta mode="dot">
        {null}<bdi>Dev · API</bdi>{false}{''}{0}{undefined}
      </InlineMeta>,
    );
    expect(host.querySelector('bdi')?.textContent).toBe('Dev · API');
    expect(host.textContent).toBe('Dev · API · 0');
    expect(host.querySelectorAll('[aria-hidden="true"]')).toHaveLength(1);
    expect(host.querySelector('[aria-hidden="true"]')?.textContent?.trim()).toBe('·');
  });

  it('leaves no separator or container behind for missing values', () => {
    expect(renderToStaticMarkup(<InlineMeta>{[false, '', '  ', null, undefined]}</InlineMeta>)).toBe('');
    expect(renderToStaticMarkup(<InlineMeta mode="dot">{null}Only{false}</InlineMeta>)).not.toContain('·');
  });

  it.each(['gap', 'stack'] as const)('keeps %s fields independently wrappable, including native time', mode => {
    const host = document.createElement('div');
    host.innerHTML = renderToStaticMarkup(
      <InlineMeta mode={mode} className="summary">Scheduled<time dateTime="2026-12-24">Today</time></InlineMeta>,
    );
    const fields = host.querySelector(`.summary.inline-meta-${mode}`)!;
    expect(Array.from(fields.children, child => child.textContent)).toEqual(['Scheduled', 'Today']);
    expect(fields.querySelector('time')?.dateTime).toBe('2026-12-24');
  });
});
