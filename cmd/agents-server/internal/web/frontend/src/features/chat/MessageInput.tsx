import { useState, useCallback, useRef, useEffect, useLayoutEffect, useMemo, useSyncExternalStore, type FormEvent, type KeyboardEvent, type ClipboardEvent, type ReactNode } from 'react';
import { ActionList, ActionMenu, Button, IconButton, Spinner } from '@primer/react';
import { ImageIcon, PaperAirplaneIcon, PlusIcon, SquareCircleIcon, TriangleDownIcon, XIcon, SyncIcon, WorkflowIcon, CommandPaletteIcon } from '@primer/octicons-react';
import { isComposing } from '@/lib/keyboard';
import type { Drafts, WorkflowPick } from '@/lib/drafts';
import { consumeDraft, registerComposer } from '@/lib/composer';
import { api } from '@/lib/api';
import { toast } from '@/lib/toast';
import { fetchAttachmentConfig, imageAffordance, uploadAttachment, isImageFile, type AttachmentMeta, type AttachmentConfig } from '@/lib/attachments';
import { SkillDraftDialog, startSkillDraft, type SkillDraft } from '@/features/chat/SkillDraftDialog';
import { NEW_SKILL_COMMAND, SlashCommandPopup, matchCommands, slashOptionID, slashQuery, matchesWorkflowName, useSlashCommands, WORKFLOW_COMMAND, type SlashCommand } from '@/features/chat/SlashMenu';

interface MessageInputProps {
  drafts: Drafts;
  sessionId: string;
  agentId?: string;
  shortcuts?: boolean;
  onSend: (text: string, attachments?: AttachmentMeta[], workflow?: WorkflowPick) => Promise<boolean>;
  onLocalSend?: (text: string) => Promise<boolean>;
  joinSlack?: { runId: string; place: string; send: (text: string) => boolean };
  onCancel: (graceful?: boolean) => void;
  disabled: boolean;
  // blocked disables the textarea itself and says why in its placeholder —
  // nothing can be sent (no agent to send to), so nothing should be typed.
  blocked?: string;
  // Keep send consequences visible even while editing a nonempty draft.
  hint?: string;
  running: boolean;
  // onQueue, while a run is live, takes the typed text instead of onSend (a
  // steer or a follow-up; text only) and answers false when nothing took it, so
  // it stays typed.
  onQueue?: (text: string, queue: 'steer' | 'follow_up') => boolean;
  // allowAttachments gates every image affordance: attachment storage is
  // configured AND the picked agent has Vision on.
  allowAttachments?: boolean;
  toolbar?: ReactNode;
  // plusItems is what the "+" menu offers after Image — the Workspace submenu while
  // unbound, null once bound; the button renders only when the menu has something.
  plusItems?: ReactNode;
}

// One image in the composer strip: uploading (localUrl preview), ready
// (server meta), or failed (kept for retry).
interface AttachmentDraft {
  key: string;
  file: File;
  localUrl: string;
  status: 'uploading' | 'ready' | 'error';
  meta?: AttachmentMeta;
}

let draftKey = 0;

export function MessageInput({ shortcuts, drafts, sessionId, agentId, onSend, onLocalSend, joinSlack, onCancel, disabled, blocked, hint, running, onQueue, allowAttachments, toolbar, plusItems }: MessageInputProps) {
  const { loadDraft, saveDraft, clearDraft, loadAttachmentDraft, saveAttachmentDraft } = drafts;
  const sending = useSyncExternalStore(drafts.subscribeSending, () => drafts.isSending(sessionId));
  const [{ text, workflow }, setDraft] = useState(() => ({ text: loadDraft(sessionId), workflow: drafts.loadWorkflow(sessionId) }));
  const [atts, setAtts] = useState<AttachmentDraft[]>([]);
  const [attCfg, setAttCfg] = useState<AttachmentConfig | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    let alive = true;
    fetchAttachmentConfig().then(cfg => { if (alive) setAttCfg(cfg); });
    return () => { alive = false; };
  }, []);

  // Restore the session's saved attachment draft (already-uploaded images
  // survive a session switch; in-flight or failed ones do not).
  useEffect(() => {
    const saved = loadAttachmentDraft(sessionId);
    setAtts(saved.map(meta => ({ key: `saved-${meta.id}`, file: null as unknown as File, localUrl: meta.url, status: 'ready' as const, meta })));
  }, [sessionId, loadAttachmentDraft]);

  // A restored draft opens with the caret at its end: React writes the initial
  // value before the element is in the document, and the browser then selects at 0.
  useEffect(() => {
    const el = textareaRef.current;
    if (!el || !el.value) return;
    el.setSelectionRange(el.value.length, el.value.length);
    el.scrollTop = el.scrollHeight;
  }, []);

  const syncAttDraft = useCallback((list: AttachmentDraft[]) => {
    saveAttachmentDraft(sessionId, list.filter(a => a.status === 'ready' && a.meta).map(a => a.meta!));
  }, [sessionId, saveAttachmentDraft]);

  const startUpload = useCallback((draft: AttachmentDraft, cfg: AttachmentConfig) => {
    uploadAttachment(draft.file, cfg).then(meta => {
      setAtts(prev => { const next = prev.map(a => a.key === draft.key ? { ...a, status: 'ready' as const, meta } : a); syncAttDraft(next); return next; });
    }).catch(err => {
      toast.error(`Image upload failed: ${err instanceof Error ? err.message : err}`);
      setAtts(prev => prev.map(a => a.key === draft.key ? { ...a, status: 'error' as const } : a));
    });
  }, [syncAttDraft]);

  // While a run is live the box queues text on it; everything a new run
  // would carry waits for one.
  const queueing = running && !!onQueue && !joinSlack;
  const workflowHint = workflow && `Workflow · ${workflow.name} · ${workflow.id.slice(0, 8)}`;
  const inputHint = blocked || (queueing ? 'Enter queues after this step' : hint || workflowHint);

  const addFiles = useCallback((files: File[]) => {
    const cfg = attCfg;
    if (queueing) {
      if (files.some(isImageFile)) toast.info('Images go with a new message — add them when this run finishes');
      return;
    }
    if (onLocalSend) {
      if (files.some(isImageFile)) toast.info('Images are unavailable in Slack conversations');
      return;
    }
    if (!cfg?.enabled || !allowAttachments) {
      if (files.some(isImageFile)) toast.info(!cfg?.enabled ? 'Image attachments are not configured on this server' : 'This agent does not accept images — enable Vision in its settings');
      return;
    }
    const images = files.filter(isImageFile);
    if (files.length > images.length) toast.info('Only png and jpeg images are accepted');
    if (images.length === 0) return;
    setAtts(prev => {
      const room = Math.max(0, cfg.max_count - prev.length);
      if (images.length > room) toast.error(`A message carries at most ${cfg.max_count} images`);
      const added = images.slice(0, room).map(f => ({
        key: `up-${++draftKey}`, file: f, localUrl: URL.createObjectURL(f), status: 'uploading' as const,
      }));
      added.forEach(d => startUpload(d, cfg));
      return [...prev, ...added];
    });
  }, [attCfg, allowAttachments, startUpload, queueing, onLocalSend]);

  const removeAtt = useCallback((key: string) => {
    setAtts(prev => {
      const gone = prev.find(a => a.key === key);
      if (gone?.meta) void api.attachments.remove(gone.meta.id).catch(() => {});
      if (gone?.localUrl.startsWith('blob:')) URL.revokeObjectURL(gone.localUrl);
      const next = prev.filter(a => a.key !== key);
      syncAttDraft(next);
      return next;
    });
  }, [syncAttDraft]);

  const handlePaste = useCallback((e: ClipboardEvent<HTMLTextAreaElement>) => {
    const files = Array.from(e.clipboardData?.files ?? []);
    if (files.length === 0) return;
    e.preventDefault();
    addFiles(files);
    // Mixed clipboards (a screenshot tool offering text + image) keep the text.
    const txt = e.clipboardData.getData('text/plain');
    if (txt) setDraft(prev => {
      const text = prev.text + txt;
      saveDraft(sessionId, text, prev.workflow);
      return { ...prev, text };
    });
  }, [addFiles, sessionId, saveDraft]);

  const updateText = (value: string, pick = workflow) => {
    if (pick) {
      const command = value.trimStart();
      if (!WORKFLOW_COMMAND.test(command) || !matchesWorkflowName(command.replace(WORKFLOW_COMMAND, ''), pick.name)) pick = undefined;
    }
    setDraft({ text: value, workflow: pick });
    saveDraft(sessionId, value, pick);
  };

  const autoResize = useCallback(() => {
    const el = textareaRef.current;
    if (!el) return;
    // Keep the full draft height even if the current dock only fits a few
    // lines. CSS can then grow it again without waiting for the next edit.
    el.style.removeProperty('--draft-height');
    el.style.setProperty('--draft-height', el.scrollHeight + 'px');
  }, []);

  useLayoutEffect(autoResize, [text, autoResize]);

  // Opening a panel can rewrap an untouched draft. Ignore height changes
  // from typing and measure outside the observer's own delivery cycle.
  useEffect(() => {
    const el = textareaRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    let width = el.offsetWidth;
    let frame = 0;
    const observer = new ResizeObserver(() => {
      if (width === el.offsetWidth) return;
      width = el.offsetWidth;
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(autoResize);
    });
    observer.observe(el, { box: 'border-box' });
    return () => { observer.disconnect(); cancelAnimationFrame(frame); };
  }, [autoResize]);

  // Receive text injected from elsewhere in the app (e.g. terminal output
  // quoted via the panel's quote button): append on its own line and focus.
  useLayoutEffect(() => {
    const insert = (injected: string) => {
      setDraft(prev => {
        const text = prev.text && !prev.text.endsWith('\n') ? prev.text + '\n' + injected : prev.text + injected;
        saveDraft(sessionId, text, prev.workflow);
        return { ...prev, text };
      });
      textareaRef.current?.focus();
    };
    const consume = (sent: string, images: Set<string>, workflowId?: string) => {
      setDraft(current => current.text === sent && current.workflow?.id === workflowId ? { text: '', workflow: undefined } : current);
      if (images.size) setAtts(current => current.filter(a => !a.meta || !images.has(a.meta.id)));
    };
    registerComposer({ drafts, sessionId, insert, consume });
    return () => registerComposer(null);
  }, [drafts, sessionId, saveDraft]);

  // Slash commands: offered while the box holds only a command prefix, narrowed
  // as typed, walked with arrows, taken with Enter/Tab; Escape or blur
  // dismisses until the text changes.
  const [draftSkill, setDraftSkill] = useState<SkillDraft | null>(null);
  useEffect(() => () => draftSkill?.controller.abort(), [draftSkill]);
  const query = slashQuery(text);
  const commands = useSlashCommands(!running && !onLocalSend && query !== null ? agentId : undefined);
  const offered = useMemo(() => (query === null ? [] : matchCommands(commands, query)), [commands, query]);
  const [dismissedFor, setDismissedFor] = useState<string | null>(null);
  const [activeIndex, setActiveIndex] = useState(0);
  const popupOpen = !running && !onLocalSend && query !== null && offered.length > 0 && dismissedFor !== text;
  useEffect(() => { setActiveIndex(0); }, [query]);
  const pick = (cmd: SlashCommand) => {
    updateText(cmd.insert, cmd.workflow);
    textareaRef.current?.focus();
  };

  const showShortcuts = shortcuts && !running && !onLocalSend && !blocked && !disabled && !sending && !text && !atts.length;
  const startCommand = (prefix: string) => {
    setDismissedFor(null);
    updateText(prefix);
    textareaRef.current?.focus();
  };

  const uploading = atts.some(a => a.status === 'uploading');
  const readyAtts = atts.filter(a => a.status === 'ready' && a.meta).map(a => a.meta!);
  const sendDisabled = sending || !!blocked || (queueing
    ? !text.trim()
    : disabled || uploading || (!text.trim() && readyAtts.length === 0));
  const image = imageAffordance(attCfg, Boolean(allowAttachments));
  const showPlus = image.enabled || plusItems != null;

  // queueAs hands the typed text to the live run and empties the box; the
  // images in the strip stay for the next new message.
  const queueAs = (queue: 'steer' | 'follow_up') => {
    const trimmed = text.trim();
    if (!onQueue || sendDisabled) return;
    if (WORKFLOW_COMMAND.test(trimmed) || NEW_SKILL_COMMAND.test(trimmed)) {
      toast.info('Send this command when the current run finishes');
      return;
    }
    if (!onQueue(trimmed, queue)) return;
    setDraft({ text: '', workflow: undefined });
    clearDraft(sessionId);
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    // Enter and form submission never opt into a Slack reply, even when a
    // Slack run started while this draft was being typed.
    if (joinSlack || sendDisabled) return;
    if (queueing) { queueAs('steer'); return; }
    const trimmed = text.trim();
    if (NEW_SKILL_COMMAND.test(trimmed)) {
      if (onLocalSend || !agentId) {
        toast.info('Create skills in a personal chat with an agent selected.');
        return;
      }
      setDraftSkill(startSkillDraft(text, trimmed.replace(NEW_SKILL_COMMAND, ''), agentId, sessionId));
      return;
    }
    // Only a regular turn carries images. A workflow starts with its brief.
    const images = !onLocalSend && !WORKFLOW_COMMAND.test(trimmed) && readyAtts.length ? readyAtts : undefined;
    if (drafts.isSending(sessionId)) return;
    drafts.setSending(sessionId, true);
    try {
      const accepted = onLocalSend ? await onLocalSend(trimmed) : await onSend(trimmed, images, workflow);
      if (!accepted) return;
      const sent = new Set(images?.map(a => a.id));
      consumeDraft(drafts, sessionId, text, sent, workflow?.id);
      for (const a of atts) {
        if (a.meta && sent.has(a.meta.id) && a.localUrl.startsWith('blob:')) URL.revokeObjectURL(a.localUrl);
      }
    } catch {
      toast.error('Could not send the message. Check the conversation before trying again.');
    } finally {
      drafts.setSending(sessionId, false);
    }
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (isComposing(e.nativeEvent)) return;
    const openTemplate = e.key === 'Enter' && text === '/new_skill' && offered[activeIndex]?.id === 'new_skill';
    if (popupOpen && !openTemplate) {
      switch (e.key) {
        case 'ArrowDown':
          e.preventDefault();
          setActiveIndex(i => (i + 1) % offered.length);
          return;
        case 'ArrowUp':
          e.preventDefault();
          setActiveIndex(i => (i - 1 + offered.length) % offered.length);
          return;
        case 'Enter':
        case 'Tab':
          e.preventDefault();
          pick(offered[Math.min(activeIndex, offered.length - 1)]);
          return;
        case 'Escape':
          e.preventDefault();
          setDismissedFor(text);
          return;
      }
    }
    if (e.key === 'Enter' && !e.shiftKey) {
      void handleSubmit(e);
    }
  };

  return (
    <div className="chat-input-container">
      {draftSkill && <SkillDraftDialog draft={draftSkill}
        onClose={() => setDraftSkill(null)}
        onSaved={() => {
          consumeDraft(drafts, sessionId, draftSkill.text, new Set());
          setDraftSkill(null);
        }}
      />}
      <form onSubmit={handleSubmit} className="chat-input-box mobile-actions">
        <SlashCommandPopup open={popupOpen} commands={offered} activeIndex={activeIndex} onPick={pick} />
        {inputHint && (!blocked || text) && <div className="chat-input-hint" role="status">
          {inputHint === workflowHint ? <span className="list-clip" title={inputHint}>{inputHint}</span> : inputHint}
        </div>}
        {atts.length > 0 && (
          <div className="chat-attachment-strip">
            {atts.map(a => (
              <div key={a.key} className={a.status === 'error' ? 'chat-attachment-error' : 'chat-attachment-chip'}>
                <img src={a.status === 'ready' && a.meta ? a.meta.url : a.localUrl} alt="" />
                {a.status === 'uploading' && <span className="chat-attachment-busy"><Spinner size="small" /></span>}
                {a.status === 'error' && attCfg && (
                  <>
                    <div className="chat-attachment-info">
                      <bdi title={a.file.name}>{a.file.name}</bdi>
                      <span>Upload failed</span>
                    </div>
                    <IconButton icon={SyncIcon} size="small" variant="invisible" aria-label="Retry upload"
                      onClick={() => {
                        setAtts(prev => prev.map(x => x.key === a.key ? { ...x, status: 'uploading' } : x));
                        startUpload(a, attCfg);
                      }} />
                  </>
                )}
                <IconButton className="chat-attachment-remove" icon={XIcon} size="small" variant="invisible" aria-label="Remove image"
                  onClick={() => removeAtt(a.key)} />
              </div>
            ))}
          </div>
        )}
        <textarea
          ref={textareaRef}
          value={text}
          onChange={(e) => updateText(e.target.value)}
          onKeyDown={handleKeyDown}
          onPaste={handlePaste}
          onBlur={() => { if (popupOpen) setDismissedFor(text); }}
          readOnly={sending}
          disabled={!!blocked}
          aria-label="Message"
          aria-description={inputHint}
          placeholder={blocked || (running ? 'Type a message' : 'Ask a question or type / for commands')}
          rows={2}
          aria-autocomplete="list"
          aria-controls={popupOpen ? 'slash-commands' : undefined}
          aria-activedescendant={popupOpen ? slashOptionID(Math.min(activeIndex, offered.length - 1)) : undefined}
        />
        <input
          ref={fileInputRef}
          type="file"
          accept="image/png,image/jpeg"
          multiple
          hidden
          onChange={(e) => { addFiles(Array.from(e.target.files ?? [])); e.target.value = ''; }}
        />
        <div className="chat-input-toolbar">
          {showPlus && (
            <ActionMenu>
              <ActionMenu.Anchor>
                <IconButton icon={PlusIcon} size="small" variant="invisible" aria-label="Add" />
              </ActionMenu.Anchor>
              <ActionMenu.Overlay>
                <ActionList>
                  <ActionList.Item disabled={!image.enabled || queueing} onSelect={() => fileInputRef.current?.click()}>
                    <ActionList.LeadingVisual><ImageIcon /></ActionList.LeadingVisual>
                    Image…
                    {queueing
                      ? <ActionList.Description variant="block">Images go with a new message.</ActionList.Description>
                      : image.hint && <ActionList.Description variant="block">{image.hint}</ActionList.Description>}
                  </ActionList.Item>
                  {plusItems}
                </ActionList>
              </ActionMenu.Overlay>
            </ActionMenu>
          )}
          {joinSlack ? (
            <Button key={joinSlack.runId} size="small" type="button" disabled={!text.trim() || sending || !!blocked}
              aria-label={'Join Slack reply · ' + joinSlack.place} title={'Send guidance for the reply to ' + joinSlack.place}
              onClick={() => {
                if (joinSlack.send(text.trim())) {
                  setDraft({ text: '', workflow: undefined });
                  clearDraft(sessionId);
                }
              }}>Join Slack reply</Button>
          ) : toolbar}
        </div>
        <div className="chat-input-toolbar-send">
          {(!running || queueing) && (
            <IconButton
              icon={PaperAirplaneIcon}
              variant={sendDisabled ? 'invisible' : 'primary'}
              aria-label={queueing ? 'Queue after this step' : 'Send'}
              type="submit"
              disabled={sendDisabled}
            />
          )}
          {running && (
            <>
              <IconButton
                icon={SquareCircleIcon}
                variant="invisible"
                aria-label={joinSlack ? 'Stop this run and its Slack relays' : 'Stop now (Shift-click to finish the current turn first)'}
                onClick={(e) => { e.preventDefault(); onCancel(e.shiftKey); }}
                style={{ color: 'var(--fgColor-danger)' }}
              />
              {/* The graceful stop and the follow-up, reachable without a
                  modifier key: a touch or keyboard user opens this menu. */}
              <ActionMenu>
                <ActionMenu.Anchor>
                  <IconButton icon={TriangleDownIcon} size="small" variant="invisible" aria-label="More actions for this run" />
                </ActionMenu.Anchor>
                <ActionMenu.Overlay>
                  <ActionList>
                    <ActionList.Item variant="danger" onSelect={() => onCancel(false)}>
                      Stop now
                      <ActionList.Description variant="block">{joinSlack ? 'Cancels this run and its Slack relays.' : 'Cancels the run where it is.'}</ActionList.Description>
                    </ActionList.Item>
                    <ActionList.Item onSelect={() => onCancel(true)}>
                      Finish this turn, then stop
                      <ActionList.Description variant="block">The current step completes; no further turn starts.</ActionList.Description>
                    </ActionList.Item>
                    {queueing && (
                      <>
                        <ActionList.Divider />
                        <ActionList.Item disabled={sendDisabled} onSelect={() => queueAs('follow_up')}>
                          Send after this run
                          <ActionList.Description variant="block">What is typed waits until this run finishes, then gets its own answer.</ActionList.Description>
                        </ActionList.Item>
                      </>
                    )}
                  </ActionList>
                </ActionMenu.Overlay>
              </ActionMenu>
            </>
          )}
        </div>
      </form>
      {shortcuts && <div className="composer-shortcuts mobile-actions">
        {showShortcuts && <>
          {commands.some(cmd => cmd.id.startsWith('workflow:')) && (
            <Button size="small" leadingVisual={WorkflowIcon} onClick={() => startCommand('/workflow')}>Run workflow</Button>
          )}
          <Button size="small" leadingVisual={CommandPaletteIcon} onClick={() => startCommand('/')}>Commands</Button>
        </>}
      </div>}
    </div>
  );
}
