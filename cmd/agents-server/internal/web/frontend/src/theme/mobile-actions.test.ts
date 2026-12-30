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
    .replace(/var\(--base-size-(4|12|36)\)/g, '$1px')
    .replace(/var\(--base-text-size-sm\)/g, '14px')
    .replace(/var\(--base-text-size-md\)/g, '16px');
}

// jsdom has no viewport layout or pseudo-element styles. Apply the phone
// rules with a child standing in for the transparent target.
let sheet: HTMLStyleElement;
beforeEach(() => {
  sheet = document.createElement('style');
  sheet.textContent = withSizes(css);
  document.head.append(sheet);
  const rules = Array.from(sheet.sheet!.cssRules) as CSSMediaRule[];
  expect(rules.map(rule => rule.conditionText)).toEqual([
    '(max-width: 767px)', '(max-width: 374px)', '(max-width: 767px), (pointer: coarse)',
  ]);
  sheet.textContent = rules.flatMap(media => Array.from(media.cssRules, rule => rule.cssText)).join('\n')
    .replace(/::(?:after|before)/g, ' > .target');
});
afterEach(() => {
  sheet.remove();
  document.body.replaceChildren();
});

function action(component: string, size = 'small') {
  return `<button data-size="${size}" data-variant="default" data-component="${component}"><span class="target"></span></button>`;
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

it('applies Primer disabled styling to field wrappers only in disabled fieldsets', () => {
  sheet.textContent = globals;
  document.body.innerHTML = `<fieldset class="readonly-form" disabled>
    <span data-component="TextInput"><input></span>
  </fieldset>`;
  const wrapper = '[data-component="TextInput"]';
  expect(style(wrapper).backgroundColor).toBe('var(--control-bgColor-disabled)');
  document.querySelector('fieldset')!.disabled = false;
  expect(style(wrapper).backgroundColor).not.toBe('var(--control-bgColor-disabled)');
});

it.each(['menuitem', 'menuitemradio', 'menuitemcheckbox'])('reserves a full touch target for %s', role => {
  document.body.innerHTML = `<ul role="menu"><li role="${role}">Select</li></ul>`;
  expect(style('li').minHeight).toBe('44px');
});

it('gives the phone account menu a full tap target on each button', () => {
  document.body.innerHTML = '<ul class="user-menu-actions"><li><button>Workflows</button></li></ul>';
  expect(style('button').minHeight).toBe('44px');
  expect(style('button').alignContent).toBe('center');
});

it('reserves separate touch targets for card names, previews and chat', () => {
  document.body.innerHTML = `<ul class="resource-cards">
    <li class="agent-card">
      <div class="resource-card-heading"><button data-component="Card.Button">Writer</button></div>
      <p><button class="list-value">Description</button></p>
      <div class="resource-card-meta"><button>Open chat</button></div>
    </li>
    <li class="sandbox-card">
      <code><button class="list-value">Image</button></code>
      <span class="sandbox-endpoint"><button class="list-value">Endpoint</button></span>
    </li>
  </ul>`;
  for (const button of document.querySelectorAll('button')) {
    const { minWidth, minHeight } = getComputedStyle(button);
    expect([minWidth, minHeight]).toEqual(['44px', '44px']);
  }
});

it.each(['side-panel', 'hub-view', 'chat-input-box'])('reserves the full target for %s actions', scope => {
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

it.each(['side-panel', 'process-timeline'])('extends the split menu away from Reject in %s', scope => {
  document.body.innerHTML = `<div class="${scope}">
    <div data-component="ButtonGroup"><div>${action('Button')}</div><div>${action('IconButton')}</div></div>
  </div>`;
  expect(style('[data-component="ButtonGroup"] > div').marginInlineEnd).toBe('0px');
  expect(style('div:last-child > button').marginInline).toBe('0 12px');
  expect(style('div:last-child > button > .target').left).toBe('calc(50% + 6px)');
});

it.each(['list-toolbar', 'settings-editor', 'hub-editor', 'hub-empty-actions', 'settings-form', 'trace-replay'])(
  'matches field and button proportions without losing the tap area in %s', scope => {
    const body = scope === 'trace-replay' ? 'data-component="Dialog.Body"' : '';
    document.body.innerHTML = `<div class="${scope}" ${body}>
      <span data-component="TextInput"><input></span><span data-component="TextInput"><select></select></span>
      ${action('Button')}${action('ActionMenu.Button')}
    </div>`;
    for (const control of document.querySelectorAll('[data-component="TextInput"], button')) {
      const s = getComputedStyle(control);
      expect([s.height, s.marginBlock]).toEqual(['36px', '4px']);
    }
    for (const field of ['input', 'select']) {
      expect([style(field).fontSize, style(field).height]).toEqual(['16px', '44px']);
    }
    expect(style('button').fontSize).toBe('14px');
    expect(style('.target').height).toBe('44px');
  },
);

it('leaves room for a split action beside list searches on narrow phones', () => {
  document.body.innerHTML = `<div class="list-toolbar">
    <span class="list-toolbar-search" data-component="TextInput">
      <span data-component="TextInput.LeadingVisual"></span><input>
    </span>
    <div data-component="ButtonGroup"><div>${action('Button')}</div><div>${action('ActionMenu.Button')}</div></div>
  </div>`;
  expect(style('[data-component="TextInput.LeadingVisual"]').display).toBe('none');
  expect(style('.list-toolbar-search').flexBasis).toBe('128px');
  for (const button of document.querySelectorAll('button')) {
    const s = getComputedStyle(button);
    expect([s.height, s.minWidth]).toEqual(['36px', '44px']);
  }
});

it('sizes regular buttons without a form wrapper and only offsets Primer tooltips', () => {
  document.body.innerHTML = `${action('Button', 'medium')}
    <span data-component="Tooltip" popover data-direction="s"></span>
    <div popover data-direction="s"></div>`;
  expect(style('button').height).toBe('36px');
  expect(style('[data-component="Tooltip"]').translate).toBe('0 6px');
  expect(style('div').translate).not.toBe('0 6px');
});

it('sizes portaled dialog actions and standalone settings icons separately', () => {
  document.body.innerHTML = `<div data-component="Dialog.Footer">${action('Dialog.FooterButton')}</div>
    <div class="settings-panel">${action('IconButton')}</div>`;
  expect(style('button').height).toBe('36px');
  const icon = style('.settings-panel button');
  expect([icon.width, icon.height, icon.marginInline]).toEqual(['32px', '32px', '6px']);
  expect(style('.settings-panel .target').height).toBe('44px');
});

it.each(['login-card', 'list-toolbar', 'settings-editor'])('keeps the 44px hit area of embedded actions in %s', scope => {
  document.body.innerHTML = `<div class="${scope}">
    <span class="list-toolbar-search" data-component="TextInput">
      <input><span data-component="TextInput.Action">${action('IconButton')}</span>
    </span></div>`;
  expect(style('.list-toolbar-search').overflow).toBe('visible');
  expect(style('button').marginBlock).toBe('0px');
  expect(style('button').height).toBe('32px');
  expect(style('.target').height).toBe('44px');
});

it('keeps segmented controls aligned with single-line fields and leaves textareas multiline', () => {
  document.body.innerHTML = `<div data-component="SegmentedControl">
    <li data-component="SegmentedControl.Button"><button><span class="target"></span></button></li>
  </div><span data-component="TextInput"><textarea></textarea></span>`;
  expect(style('div').height).toBe('36px');
  expect(style('li').minWidth).toBe('44px');
  expect(style('.target').height).toBe('44px');
  expect(style('[data-component="TextInput"]').height).not.toBe('36px');
  expect(style('textarea').fontSize).toBe('16px');
});

it('keeps Stop at the far edge of the task row', () => {
  document.body.innerHTML = `<div class="side-panel">
    <button data-size="small" data-variant="invisible" data-component="IconButton" class="task-row-stop"></button>
  </div>`;
  expect(style('.task-row-stop').marginInlineStart).toBe('auto');
});

it('reserves separate phone targets for sidebar controls and keeps the scope short', () => {
  document.body.innerHTML = `<header class="mobile-header">
    ${action('IconButton')}<button class="user-menu-compact"><span class="target"></span></button>
  </header><div class="sidebar-actions">
    ${action('IconButton')}
    <button class="sidebar-origin" data-size="medium" data-variant="invisible">All<span class="sidebar-origin-suffix"> sessions</span><span class="target"></span></button>
    ${action('IconButton')}${action('IconButton')}
  </div><div class="sidebar-search">${action('IconButton')}</div>
  <div class="sidebar-more">${action('Button')}</div>`;
  expect(style('.sidebar-origin-suffix').display).toBe('none');
  expect(style('.sidebar-actions').gap).toBe('0px');
  for (const b of document.querySelectorAll('button')) {
    expect(getComputedStyle(b).height).toBe('32px');
    const target = getComputedStyle(b.querySelector('.target')!);
    expect([target.minWidth, target.height]).toEqual(['44px', '44px']);
  }
});

function mountSessionRow() {
  document.body.innerHTML = `<ul class="sidebar-scroll">
    <li class="session-row" data-active>
      <button><span data-component="ActionList.Item.Label"><span class="session-title">Review</span></span></button>
      <span class="session-kebab"><button aria-expanded="false"><span class="target"></span></button></span>
    </li>
  </ul>`;
  sheet.textContent = withSizes(sessionCss);
}

it('overlays the desktop session menu only on hover, keyboard focus or menu open', () => {
  mountSessionRow();
  const desktop = Array.from(sheet.sheet!.cssRules).find(rule =>
    rule instanceof CSSMediaRule && rule.conditionText.includes('pointer: fine')) as CSSMediaRule;
  expect(desktop.conditionText).toContain('hover: hover');
  sheet.textContent += Array.from(desktop.cssRules, rule => rule.cssText).join('\n')
    .replace(/:hover/g, '.hover').replace(/:focus-visible/g, '.keyboard');
  const row = document.querySelector('.session-row')!;
  const menu = document.querySelector('.session-kebab button')!;
  const label = '[data-component="ActionList.Item.Label"]';
  expect(style('.session-kebab').position).toBe('absolute');
  expect(style('.session-kebab').opacity).toBe('0');
  expect(style('.session-kebab').pointerEvents).toBe('none');
  expect(style(label).paddingInlineEnd).not.toBe('32px');
  for (const state of ['hover', 'keyboard', 'open']) {
    row.classList.toggle('hover', state === 'hover');
    menu.classList.toggle('keyboard', state === 'keyboard');
    menu.setAttribute('aria-expanded', String(state === 'open'));
    expect(style('.session-kebab').opacity).not.toBe('0');
    expect(style('.session-kebab').pointerEvents).not.toBe('none');
    expect(style(label).paddingInlineEnd).toBe('32px');
  }
});

it('keeps clipped titles on one line and a separate menu column on touch', () => {
  mountSessionRow();
  expect(style('.session-title').whiteSpace).toBe('nowrap');
  expect(style('.session-title').textOverflow).toBe('ellipsis');
  const fade = Array.from(sheet.sheet!.cssRules).find(rule =>
    rule instanceof CSSMediaRule && rule.conditionText === '(forced-colors: none)') as CSSMediaRule;
  sheet.textContent += Array.from(fade.cssRules, rule => rule.cssText).join('\n');
  document.querySelector('.session-row > button')!.setAttribute('data-title-clipped', 'true');
  expect(style('.session-title').textOverflow).toBe('clip');
  expect(style('.session-title').maskImage).toContain('linear-gradient');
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

it('leaves full rows, switches and the session list’s own menu targets alone', () => {
  document.body.innerHTML = `<div class="side-panel">
    <button class="task-row-open"></button><button role="switch" data-size="small"></button>
  </div><div class="session-kebab">${action('IconButton')}</div>`;
  for (const button of document.querySelectorAll('button')) expect(getComputedStyle(button).height).not.toBe('32px');
});
