// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it } from 'vitest';
import css from './mobile-actions.css?raw';
import sessionCss from '@/features/sessions/sessions.css?raw';
import terminalCss from '@/features/terminal/terminal.css?raw';
import globals from './globals.css?raw';

// jsdom leaves custom properties unresolved.
function withSizes(source: string) {
  return source.replace(/var\(--touch-target\)/g, '44px')
    .replace(/var\(--touch-control\)/g, '32px')
    .replace(/var\(--touch-inset\)/g, '6px')
    .replace(/var\(--base-size-12\)/g, '12px');
}

// jsdom has no viewport layout or pseudo-element styles. Apply the phone
// rules with a child standing in for the transparent target.
let sheet: HTMLStyleElement;
beforeEach(() => {
  sheet = document.createElement('style');
  sheet.textContent = withSizes(css);
  document.head.append(sheet);
  const rules = Array.from(sheet.sheet!.cssRules) as CSSMediaRule[];
  expect(rules.map(rule => rule.conditionText)).toEqual(['(max-width: 767px)', '(max-width: 767px), (pointer: coarse)']);
  sheet.textContent = rules.flatMap(media => Array.from(media.cssRules, rule => rule.cssText)).join('\n')
    .replace(/::(?:after|before)/g, ' > .target');
});
afterEach(() => {
  sheet.remove();
  document.body.replaceChildren();
});

function action(component: string) {
  return `<button data-size="small" data-variant="default" data-component="${component}"><span class="target"></span></button>`;
}
const style = (selector: string) => getComputedStyle(document.querySelector(selector)!);

it('shares the desktop footer height with the collapsed terminal in both sidebar layouts', () => {
  sheet.textContent = globals + terminalCss;
  document.body.innerHTML = `<div class="sidebar-footer"></div><div class="sidebar-rail-account"></div>
    <div class="terminal-panel terminal-panel-collapsed"></div>`;
  for (const bar of ['.sidebar-footer', '.sidebar-rail-account', '.terminal-panel']) {
    expect(style(bar).height).toBe('var(--bottom-bar-height)');
  }
});

it.each(['session-actions-menu', 'row-actions-menu'])('reserves a full touch target in %s', scope => {
  document.body.innerHTML = `<ul class="${scope}"><li role="menuitem">Rename</li></ul>`;
  expect(style('li').minHeight).toBe('44px');
});

it('gives the phone account menu a full tap target on each button', () => {
  document.body.innerHTML = '<ul class="user-menu-actions"><li><button>Workflows</button></li></ul>';
  expect(style('button').minHeight).toBe('44px');
  expect(style('button').alignContent).toBe('center');
});

it.each(['side-panel', 'hub-view', 'mobile-actions'])('reserves the full target for %s actions', scope => {
  document.body.innerHTML = `<div class="${scope}">${action('Button')}${action('IconButton')}</div>`;
  const text = style('button:first-child');
  expect(text.height).toBe('32px');
  expect(text.marginBlock).toBe('6px');
  const icon = style('button:last-child');
  expect([icon.width, icon.minWidth, icon.height, icon.marginInline]).toEqual(['32px', '32px', '32px', '6px']);
  for (const target of document.querySelectorAll('.target')) {
    const area = getComputedStyle(target);
    expect([area.position, area.minWidth, area.height]).toEqual(['absolute', '44px', '44px']);
  }
});

it.each(['side-panel', 'process-timeline mobile-actions'])('extends the split menu away from Reject in %s', scope => {
  document.body.innerHTML = `<div class="${scope}">
    <div data-component="ButtonGroup"><div>${action('Button')}</div><div>${action('IconButton')}</div></div>
  </div>`;
  expect(style('[data-component="ButtonGroup"] > div').marginInlineEnd).toBe('0px');
  expect(style('div:last-child > button').marginInline).toBe('0 12px');
  expect(style('div:last-child > button > .target').left).toBe('calc(50% + 6px)');
});

it('keeps Stop at the far edge of the task row', () => {
  document.body.innerHTML = `<div class="side-panel">
    <button data-size="small" data-variant="invisible" data-component="IconButton" class="task-row-stop"></button>
  </div>`;
  expect(style('.task-row-stop').marginInlineStart).toBe('auto');
});

it('reserves separate phone targets for sidebar controls and keeps the scope short', () => {
  document.body.innerHTML = `<header class="mobile-header mobile-actions">
    ${action('IconButton')}<button class="user-menu-compact"><span class="target"></span></button>
  </header><div class="sidebar-actions mobile-actions">
    ${action('IconButton')}
    <button class="sidebar-origin" data-size="medium" data-variant="invisible">All<span class="sidebar-origin-suffix"> sessions</span><span class="target"></span></button>
    ${action('IconButton')}${action('IconButton')}
  </div><div class="sidebar-search mobile-actions">${action('IconButton')}</div>
  <button class="sidebar-more-button"><span class="target"></span></button>`;
  expect(style('.sidebar-origin-suffix').display).toBe('none');
  expect(style('.sidebar-actions').gap).toBe('0px');
  for (const b of document.querySelectorAll('button')) {
    expect(getComputedStyle(b).height).toBe('32px');
    const target = getComputedStyle(b.querySelector('.target')!);
    expect([target.minWidth, target.height]).toEqual(['44px', '44px']);
  }
});

it('keeps a fixed menu column beside session titles and expands only its hit area on touch', () => {
  document.body.innerHTML = `<ul class="sidebar-scroll">
    <li class="session-row">
      <button><span class="session-title">Review</span></button>
      <span class="session-kebab"><button><span class="target"></span></button></span>
    </li>
  </ul>`;
  sheet.textContent = withSizes(sessionCss);
  expect(style('.session-title').whiteSpace).toBe('nowrap');
  expect(style('.session-title').textOverflow).toBe('ellipsis');
  expect(style('.session-kebab').flexBasis).toBe('32px');
  const touch = Array.from(sheet.sheet!.cssRules).find(rule =>
    rule instanceof CSSMediaRule && rule.conditionText.includes('pointer: coarse')) as CSSMediaRule;
  expect(touch.conditionText).toContain('max-width: 767px');
  sheet.textContent += Array.from(touch.cssRules, rule => rule.cssText).join('\n').replace(/::after/g, ' > .target');
  expect(style('.session-row > button').minHeight).toBe('44px');
  expect(style('.session-kebab').flexBasis).toBe('44px');
  expect(style('.session-kebab').position).toBe('relative');
  const more = style('.session-kebab button');
  expect([more.width, more.height, more.position]).toEqual(['32px', '32px', 'static']);
  expect(style('.target').position).toBe('absolute');
  expect(style('.target').inset).toBe('0px');
});

it('leaves full rows, switches and unrelated dialogs alone', () => {
  document.body.innerHTML = `<div class="side-panel">
    <button class="task-row-open"></button><button role="switch" data-size="small"></button>
  </div><div class="settings-panel">${action('Button')}</div>`;
  for (const button of document.querySelectorAll('button')) expect(getComputedStyle(button).height).not.toBe('32px');
});
