import { useEffect, useRef, useState } from 'react';
import { Button, Dialog, Flash, Spinner, Textarea } from '@primer/react';
import { api } from '@/lib/api';
import { invalidate } from '@/lib/apiCache';
import { useAsyncMarkdown } from '@/lib/markdown';
import { NEW_SKILL_TEMPLATE } from '@/lib/skills';
import { toast } from '@/lib/toast';

export interface SkillDraft {
  text: string;
  result?: Promise<{ content: string }>;
  controller: AbortController;
}

// Start generation only from a submit event. Rendering or reopening a panel
// must never incur a second model call.
export function startSkillDraft(text: string, request: string, agentId: string, sessionId: string): SkillDraft {
  const controller = new AbortController();
  const result = request ? api.agents.draftSkill(agentId, request, sessionId, controller.signal) : undefined;
  return { text, result, controller };
}

export function SkillDraftDialog({ draft, onClose, onSaved }: {
  draft: SkillDraft;
  onClose: () => void;
  onSaved: () => void;
}) {
  const [content, setContent] = useState(draft.result ? '' : NEW_SKILL_TEMPLATE);
  const [loading, setLoading] = useState(!!draft.result);
  const [preview, setPreview] = useState(false);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const submitting = useRef(false);
  const html = useAsyncMarkdown(preview ? content : '');

  useEffect(() => {
    let active = true;
    draft.result?.then(({ content }) => {
      if (active) setContent(content);
    }, (e: Error) => {
      if (!active) return;
      setError(e.message || 'Could not generate a draft. Close to retry or edit the template.');
      setContent(NEW_SKILL_TEMPLATE);
    }).finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [draft]);

  const close = () => {
    if (submitting.current) return;
    draft.controller.abort();
    onClose();
  };

  const save = async () => {
    if (!content.trim() || loading || submitting.current) return;
    submitting.current = true;
    setSaving(true);
    setError('');
    try {
      await api.skills.create({ content, scope: 'private' });
      invalidate('skills');
      toast.success('Private skill created');
      onSaved();
    } catch (e) {
      setError((e as Error).message || 'Could not save the skill.');
      setPreview(false);
    } finally {
      submitting.current = false;
      setSaving(false);
    }
  };

  return (
    <Dialog title="New skill" onClose={close} width="large" footerButtons={[
      { content: 'Cancel', onClick: close, disabled: saving },
      { content: saving ? 'Saving…' : 'Create private skill', onClick: save, buttonType: 'primary', disabled: loading || saving || !content.trim() },
    ]}>
      {loading ? (
        <div className="skill-draft-status" role="status"><Spinner size="small" />Drafting SKILL.md with the selected agent’s model…</div>
      ) : (
        <>
          {error && <Flash variant="danger">{error}</Flash>}
          <div className="skill-draft-toolbar">
            <strong>SKILL.md</strong>
            <Button size="small" onClick={() => setPreview(v => !v)}>{preview ? 'Edit' : 'Preview'}</Button>
          </div>
          {preview
            ? <div className="skill-draft-preview markdown-body" dangerouslySetInnerHTML={{ __html: html }} />
            : <Textarea autoFocus aria-label="SKILL.md" block className="skill-draft-editor" resize="vertical"
                value={content} disabled={saving} onChange={e => setContent(e.target.value)} />}
          <p className="env-editor-hint">Only you can use this skill. Agents with a limited skill selection need it enabled in settings.</p>
        </>
      )}
    </Dialog>
  );
}
