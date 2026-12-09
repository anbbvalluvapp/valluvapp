import React, { useState, useEffect, useRef } from 'react';
import { useI18n } from '../services/i18n.jsx';
import { selfApi } from '../services/selfApi.js';
import { SendIcon, ChevronIcon } from './Icons.jsx';

function renderInlineMarkdown(text) {
  const tokens = String(text || '').split(/(`[^`]+`|\*\*[^*]+\*\*)/g);
  return tokens.map((tok, i) => {
    if (tok.startsWith('**') && tok.endsWith('**') && tok.length > 4) {
      return <strong key={i}>{tok.slice(2, -2)}</strong>;
    }
    if (tok.startsWith('`') && tok.endsWith('`') && tok.length > 2) {
      return <code key={i}>{tok.slice(1, -1)}</code>;
    }
    return tok;
  });
}

function SafeMarkdown({ content }) {
  const lines = String(content || '').replace(/\r\n/g, '\n').split('\n');
  const blocks = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];
    const trimmed = line.trim();
    if (!trimmed) {
      i++;
      continue;
    }

    if (/^###\s+/.test(trimmed)) {
      blocks.push(<h4 key={blocks.length}>{renderInlineMarkdown(trimmed.replace(/^###\s+/, ''))}</h4>);
      i++;
      continue;
    }
    if (/^#{1,2}\s+/.test(trimmed)) {
      blocks.push(<h3 key={blocks.length}>{renderInlineMarkdown(trimmed.replace(/^#{1,2}\s+/, ''))}</h3>);
      i++;
      continue;
    }

    if (trimmed.includes('|') && i + 1 < lines.length && /^\|?[\s:-]+\|/.test(lines[i + 1].trim())) {
      const parseRow = (rowStr) =>
        rowStr
          .trim()
          .replace(/^\|/, '')
          .replace(/\|$/, '')
          .split('|')
          .map((c) => c.trim());
      const headers = parseRow(trimmed);
      i += 2;
      const bodyRows = [];
      while (i < lines.length && lines[i].includes('|')) {
        bodyRows.push(parseRow(lines[i]));
        i++;
      }
      blocks.push(
        <div key={blocks.length} className="sc-md-table-wrap">
          <table className="sc-md-table">
            <thead>
              <tr>{headers.map((h, hi) => <th key={hi}>{renderInlineMarkdown(h)}</th>)}</tr>
            </thead>
            <tbody>
              {bodyRows.map((r, ri) => (
                <tr key={ri}>
                  {headers.map((_, ci) => <td key={ci}>{renderInlineMarkdown(r[ci] || '')}</td>)}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      );
      continue;
    }

    if (/^[-*]\s+/.test(trimmed)) {
      const items = [];
      while (i < lines.length && /^[-*]\s+/.test(lines[i].trim())) {
        items.push(lines[i].trim().replace(/^[-*]\s+/, ''));
        i++;
      }
      blocks.push(
        <ul key={blocks.length}>
          {items.map((it, idx) => <li key={idx}>{renderInlineMarkdown(it)}</li>)}
        </ul>
      );
      continue;
    }

    blocks.push(<p key={blocks.length}>{renderInlineMarkdown(trimmed)}</p>);
    i++;
  }

  return <div className="sc-md">{blocks}</div>;
}

function extractResultCards(steps) {
  if (!Array.isArray(steps)) return [];
  const cards = [];
  for (const step of steps) {
    if (!step || step.error) continue;
    const kind = step.kind ?? step.Kind ?? '';
    if (kind === 'schema' || kind === 'mutation') continue;
    if ((step.is_result === false) || (step.IsResult === false)) continue;

    const rawRes = step.data ?? step.Data ?? step.Result ?? step.result;
    if (!rawRes) continue;
    const res = rawRes.Payload && typeof rawRes.Payload === 'object' && !Array.isArray(rawRes.Payload)
      ? rawRes.Payload
      : rawRes;
    const rows = Array.isArray(res)
      ? res
      : Array.isArray(res.records)
      ? res.records
      : Array.isArray(rawRes.Payload)
      ? rawRes.Payload
      : (typeof res === 'object' ? [res] : []);
    const entity = step.entity || step.Entity || step.args?.entity || step.Args?.entity || step.args?.search_spec?.root?.type || '';
    for (const r of rows) {
      if (!r || typeof r !== 'object' || !r.Id) continue;
      if (r.RequestNumber) {
        cards.push({ kind: 'sr', id: r.Id, title: r.Title || r.RequestNumber, subtitle: `${r.RequestNumber} · ${r.Status || ''}` });
      } else {
        const title = r._displayLabel || r.ClaimNumber || r.AccountNumber || r.BillNumber || r.AuthNumber || r.PolicyNumber || r.Title || `#${r.Id}`;
        if (entity) {
          cards.push({ kind: 'record', entity, id: r.Id, title, subtitle: entity });
        }
      }
      if (cards.length >= 6) return cards;
    }
  }
  return cards;
}

function StepsCollapsible({ bullets, label, defaultOpen = false, alwaysShow = false }) {
  const [open, setOpen] = useState(defaultOpen);
  if (!alwaysShow && (!bullets || bullets.length === 0)) return null;
  const count = Array.isArray(bullets) ? bullets.length : 0;
  return (
    <div className="sc-steps-box">
      <button
        type="button"
        className="sc-steps-toggle"
        aria-expanded={open}
        onClick={() => setOpen((v) => !v)}
      >
        <span>{label}{count > 0 ? ` (${count})` : ''}</span>
        <ChevronIcon size={12} direction={open ? 'down' : 'right'} />
      </button>
      {open && count > 0 && (
        <ul className="sc-steps-list">
          {bullets.map((b, i) => <li key={i}>{b}</li>)}
        </ul>
      )}
    </div>
  );
}

export default function ChatStage({
  me,
  conversationId,
  onConversationCreated,
  onOpenRecord,
  onOpenSR,
  onOpenRaiseSR
}) {
  const { t, resolveGridLabel } = useI18n();
  const [messages, setMessages] = useState([]);
  const [input, setInput] = useState('');
  const [streaming, setStreaming] = useState(false);
  const [liveBullets, setLiveBullets] = useState([]);
  const [error, setError] = useState('');
  const bottomRef = useRef(null);
  const abortRef = useRef(null);

  useEffect(() => {
    if (!conversationId) {
      setMessages([]);
      setError('');
      return;
    }
    let cancelled = false;
    selfApi
      .getConversation(conversationId)
      .then((data) => {
        if (cancelled) return;
        const turns = Array.isArray(data?.contents)
          ? data.contents
          : Array.isArray(data?.Contents)
          ? data.Contents
          : (Array.isArray(data?.Prompts) ? data.Prompts : []);
        const loaded = [];
        for (const p of turns) {
          const promptText = p.Prompt ?? p.prompt;
          const responseText = p.Response ?? p.response;
          if (promptText) loaded.push({ role: 'user', content: promptText });
          if (responseText) {
            const rawSteps = p.Steps ?? p.steps;
            let stepBullets = [];
            if (Array.isArray(rawSteps)) {
              stepBullets = rawSteps.map((s) => s.bullet || s.Bullet || s.tool_name || s.ToolName || s.text).filter(Boolean);
            } else if (Array.isArray(rawSteps?.bullets)) {
              stepBullets = rawSteps.bullets.map((b) => (typeof b === 'string' ? b : (b?.text || b?.Text || ''))).filter(Boolean);
            }
            const rawTeds = Array.isArray(p.ToolExecutions) ? p.ToolExecutions : (Array.isArray(p.tool_executions) ? p.tool_executions : []);
            const parsedResults = [];
            for (const ted of rawTeds) {
              const rawOut = ted?.Output ?? ted?.output;
              if (!rawOut || typeof rawOut !== 'string') continue;
              try {
                const parsed = JSON.parse(rawOut);
                if (parsed && typeof parsed === 'object') parsedResults.push(parsed);
              } catch {
                // ignore malformed execution output
              }
            }
            loaded.push({
              role: 'assistant',
              content: responseText,
              bullets: stepBullets,
              cards: extractResultCards(parsedResults.length > 0 ? parsedResults : (Array.isArray(rawSteps) ? rawSteps : []))
            });
          }
        }
        setMessages(loaded);
      })
      .catch((e) => {
        if (!cancelled) setError(e.message || t('common.error'));
      });
    return () => {
      cancelled = true;
    };
  }, [conversationId]);

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ behavior: 'smooth' });
  }, [messages, liveBullets]);

  const starters = [];
  const firstNav = (me?.navigation || []).find((n) => n.tier !== 'tier2');
  if (firstNav) {
    starters.push(t('chat.starterSummary', { entity: resolveGridLabel(firstNav.i18nKey, firstNav.entity) }));
  }
  starters.push(t('chat.starterSupport'));
  starters.push(t('chat.starterHelp'));

  const handleSend = async (promptText) => {
    const query = (promptText !== undefined ? promptText : input).trim();
    if (!query || streaming) return;

    setError('');
    setInput('');
    setMessages((prev) => [...prev, { role: 'user', content: query }]);
    setStreaming(true);
    setLiveBullets([]);

    const collectedBullets = [];
    const ctrl = new AbortController();
    abortRef.current = ctrl;

    try {
      const finalData = await selfApi.streamChat({
        query,
        conversationId,
        signal: ctrl.signal,
        onEvent: (evt) => {
          if ((evt.type === 'step' || evt.type === 'bullet' || evt.type === 'status' || evt.type === 'tool') && (evt.bullet || evt.message || evt.content)) {
            const msg = String(evt.bullet || evt.message || evt.content).trim();
            if (msg && collectedBullets[collectedBullets.length - 1] !== msg) {
              collectedBullets.push(msg);
              setLiveBullets([...collectedBullets]);
            }
          }
        }
      });

      const answer = finalData?.reply || finalData?.response || finalData?.Response || '';
      const results = finalData?.results || finalData?.Results || finalData?.steps || finalData?.Steps || [];
      const newConvId = finalData?.conversation_id || finalData?.conversationId || finalData?.ConversationId || conversationId;
      const metricBullets = Array.isArray(finalData?.metrics?.bullets)
        ? finalData.metrics.bullets.map((b) => (typeof b === 'string' ? b : (b?.text || b?.Text || ''))).filter(Boolean)
        : [];
      const bullets = collectedBullets.length > 0
        ? collectedBullets
        : (metricBullets.length > 0
            ? metricBullets
            : (Array.isArray(results) ? results.map((s) => s.bullet || s.Bullet || s.tool_name || s.ToolName).filter(Boolean) : []));

      setMessages((prev) => [
        ...prev,
        {
          role: 'assistant',
          content: answer,
          bullets,
          cards: extractResultCards(results)
        }
      ]);
      if (newConvId && newConvId !== conversationId) {
        onConversationCreated?.(newConvId);
      } else {
        onConversationCreated?.(newConvId, true);
      }
    } catch (e) {
      if (e.name !== 'AbortError') {
        setError(e.message || t('common.error'));
      }
    } finally {
      setStreaming(false);
      setLiveBullets([]);
      abortRef.current = null;
    }
  };

  const handleKeyDown = (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      handleSend();
    }
  };

  const firstName = me?.user?.firstName || me?.user?.displayName || me?.user?.loginId || '';

  return (
    <div className="sc-chat-wrap">
      <div className="sc-chat-feed">
        <div className="sc-chat-inner">
          {messages.length === 0 && !streaming && (
            <div className="sc-chat-welcome">
              <h1>{t('chat.welcomeTitle', { name: firstName })}</h1>
              <p className="sc-muted">{t('chat.welcomeSubtitle')}</p>
              <div className="sc-chip-grid">
                {starters.map((s, idx) => (
                  <button key={idx} type="button" className="sc-chip-card" onClick={() => handleSend(s)}>
                    {s}
                  </button>
                ))}
              </div>
            </div>
          )}

          {messages.map((m, idx) =>
            m.role === 'user' ? (
              <div key={idx} className="sc-msg-user">
                {m.content}
              </div>
            ) : (
              <div key={idx} className="sc-turn-assistant">
                <StepsCollapsible bullets={m.bullets} label={t('chat.thinkingProcess')} />
                <div className="sc-msg-bot">
                  <SafeMarkdown content={m.content} />
                  {m.cards && m.cards.length > 0 && (
                    <div className="sc-inline-cards">
                      {m.cards.map((card, cIdx) => (
                        <div key={cIdx} className="sc-inline-card">
                          <strong style={{ fontSize: '0.88rem' }}>{card.title}</strong>
                          <span className="sc-muted" style={{ fontSize: '0.78rem' }}>{card.subtitle}</span>
                          <div style={{ display: 'flex', gap: '0.4rem', flexWrap: 'wrap', marginTop: '0.2rem' }}>
                            {card.kind === 'sr' ? (
                              <button type="button" className="sc-btn sc-btn-sm" onClick={() => onOpenSR?.(card.id)}>
                                {t('chat.viewRecord')}
                              </button>
                            ) : (
                              <>
                                <button type="button" className="sc-btn sc-btn-sm" onClick={() => onOpenRecord?.(card.entity, card.id)}>
                                  {t('chat.viewRecord')}
                                </button>
                                <button type="button" className="sc-btn sc-btn-ghost sc-btn-sm" onClick={() => onOpenRaiseSR?.(card.entity, card.id)}>
                                  {t('chat.raiseHelp')}
                                </button>
                              </>
                            )}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            )
          )}

          {streaming && (
            <StepsCollapsible
              bullets={liveBullets}
              label={t('chat.liveProgress')}
              defaultOpen
              alwaysShow
            />
          )}

          {error && <div className="sc-alert sc-alert-danger">{error}</div>}
          <div ref={bottomRef} />
        </div>
      </div>

      <div className="sc-composer-outer">
        <div className="sc-composer-box">
          <textarea
            rows={1}
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={handleKeyDown}
            placeholder={t('chat.placeholder')}
            disabled={streaming}
          />
          <button
            type="button"
            className="sc-send-btn"
            disabled={streaming || !input.trim()}
            onClick={() => handleSend()}
            aria-label={streaming ? t('chat.sending') : t('chat.send')}
            title={streaming ? t('chat.sending') : t('chat.send')}
          >
            <SendIcon size={18} />
          </button>
        </div>
      </div>
    </div>
  );
}
