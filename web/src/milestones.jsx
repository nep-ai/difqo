import React, { useEffect, useState } from 'react'

const statusLabels = { planned: 'Planned', active: 'In progress', blocked: 'Blocked', complete: 'Complete' }
const emptyDraft = { title: '', status: 'planned', next_action: '' }

export function milestonePath(project) {
  return '/chief/projects/' + encodeURIComponent(project.id) + '/milestones'
}

export function ProjectMilestones({ project, runs, request, saving, setSaving }) {
  const [open, setOpen] = useState(false)
  const [milestones, setMilestones] = useState(null)
  const [draft, setDraft] = useState(null)
  const [error, setError] = useState('')
  const [loadError, setLoadError] = useState('')
  const [reload, setReload] = useState(0)
  const root = milestonePath(project)
  const query = '?' + new URLSearchParams({ binding: project.binding })

  useEffect(() => {
    if (!open || saving) return
    const controller = new AbortController()
    request(root + query, { signal: controller.signal })
      .then(response => response.json())
      .then(rows => {
        if (controller.signal.aborted) return
        setMilestones(rows)
        setLoadError('')
      })
      .catch(() => {
        if (!controller.signal.aborted) setLoadError('Couldn’t load milestones for this project.')
      })
    return () => controller.abort()
  }, [open, root, query, reload, saving])

  function edit(item) {
    setError('')
    setDraft(item)
  }

  async function save(event) {
    event.preventDefault()
    if (saving) return
    setSaving(true)
    setError('')
    try {
      const { id, revision, request_id, title, status, next_action } = draft
      const response = await request(root + (id ? '/' + id : '') + query, {
        method: id ? 'PUT' : 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ title, status, next_action, revision, request_id }),
      })
      const saved = await response.json()
      setMilestones(rows => [saved, ...(rows ?? []).filter(row => row.id !== saved.id)])
      setDraft(null)
    } catch (err) {
      setError([400, 409].includes(err.status) ? err.message : 'Couldn’t confirm the save. Try again.')
    } finally {
      setSaving(false)
    }
  }

  return <details className="project-milestones" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary>Milestones</summary>
    {loadError && <p role="alert">{loadError}{' '}
      <button type="button" onClick={() => setReload(value => value + 1)}>Retry</button>
    </p>}
    {!milestones && !loadError && <p role="status">Loading milestones…</p>}
    {milestones?.length === 0 && <p>No milestones for {project.name}.</p>}
    {milestones?.length > 0 && <ul>
      {milestones.map(item => {
        const linked = runs.filter(run => run.milestone.id === item.id)
        return <li key={item.id}>
          <div className="actions milestone-heading">
            <strong>{item.title}</strong>
            <span className={'badge' + (item.status === 'blocked' ? ' attention' : item.status === 'complete' ? ' good' : '')}>{statusLabels[item.status]}</span>
            <button type="button" className="subtle" disabled={!!draft || saving} aria-label={'Edit ' + item.title}
              onClick={() => edit(item)}>Edit</button>
          </div>
          {item.next_action && <p>{item.next_action}</p>}
          <small>Updated <time dateTime={item.updated_at}>{new Date(item.updated_at).toLocaleString()}</time></small>
          {linked.length > 0 && <details>
            <summary>Recent runs ({linked.length})</summary>
            <ul>{linked.map(run => <li key={run.id}>
              <a href={'#goal-' + run.id}>{run.goal}</a> · {run.label}
            </li>)}</ul>
          </details>}
        </li>
      })}
    </ul>}
    {!draft && milestones && <button type="button" className="subtle" disabled={saving}
      onClick={() => edit({ ...emptyDraft, request_id: crypto.randomUUID() })}>Add milestone</button>}
    {draft && <form className="project-setup" onSubmit={save}>
      <label>Milestone title<input required maxLength={160} value={draft.title} readOnly={saving}
        onChange={event => setDraft({ ...draft, title: event.target.value })} /></label>
      <div className="milestone-status">
        <label htmlFor="milestone-status">Status</label>
        <select id="milestone-status" value={draft.status} disabled={saving}
          onChange={event => setDraft({ ...draft, status: event.target.value })}>
          {Object.entries(statusLabels).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
      </div>
      <label>Next action<textarea rows={2} maxLength={1000} value={draft.next_action} readOnly={saving}
        onChange={event => setDraft({ ...draft, next_action: event.target.value })} /></label>
      {error && <p role="alert">{error}</p>}
      <div className="actions">
        <button className="primary" disabled={saving}>{saving ? 'Saving…' : 'Save milestone'}</button>
        <button type="button" disabled={saving} onClick={() => { edit(null); setReload(value => value + 1) }}>Cancel</button>
      </div>
    </form>}
  </details>
}
