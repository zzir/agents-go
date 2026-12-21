import { useState } from 'react';

// AgentAvatar: the agent's built-in picture when set (and it loads), otherwise
// the first letter of its name. The picker fills a tile, other uses are round.
export function AgentAvatar({ name, avatar, size = 20 }: { name?: string; avatar?: string; size?: number | 'fill' }) {
  const [failed, setFailed] = useState<string | null>(null);
  const style = size === 'fill'
    ? { width: '100%', height: '100%' }
    : { width: size, height: size, fontSize: Math.round(size * 0.45) };
  return avatar && failed !== avatar
    ? <img className="user-avatar" style={style} src={avatar} alt="" onError={() => setFailed(avatar)} />
    : <span className="user-avatar" style={style} aria-hidden>{(name || '').trim() ? name!.trim()[0].toUpperCase() : '?'}</span>;
}
