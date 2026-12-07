import { useEffect, useState } from 'react'

const preference = 'difqo.attention-alerts.enabled'
const deliveredKey = 'difqo.attention-alerts.delivered'

function readPreference() {
  try {
    return localStorage.getItem(preference) === 'yes'
  } catch {
    return false
  }
}

function alertKey({ goal, reason }) {
  return JSON.stringify([goal.id, goal.attempt?.id ?? null, reason])
}

// All local tabs share the delivery ledger. The origin lock ensures that only
// one tab can show an alert for a particular attempt and attention reason.
async function remember(items, deliver) {
  await navigator.locks.request(deliveredKey, () => {
    if (deliver && (!readPreference() || Notification.permission !== 'granted')) return
    const previous = new Set(JSON.parse(localStorage.getItem(deliveredKey) ?? '[]'))
    const active = items.map(alertKey)
    const pending = items.filter(item => !previous.has(alertKey(item)))
    if (!pending.length) return
    const history = [...new Set([...active, ...previous])].slice(0, 1000)
    // Reserve before requesting an OS notification. An ambiguous delivery
    // cannot cause a second notification after a process crash.
    localStorage.setItem(deliveredKey, JSON.stringify(history))
    if (deliver) for (const item of pending) deliver(item)
  })
}

export function useAttentionAlerts(items, ready, inspect) {
  const available = typeof Notification !== 'undefined' && !!navigator.locks
  const [enabled, setEnabled] = useState(readPreference)
  const [changing, setChanging] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    function sync(event) {
      if (event.key === preference || event.key === null) setEnabled(readPreference())
    }
    window.addEventListener('storage', sync)
    return () => window.removeEventListener('storage', sync)
  }, [])

  useEffect(() => {
    if (!available || !enabled || !ready || !items.length) return
    remember(items, item => {
      const { goal, reason } = item
      const project = goal.chief_project?.name ?? goal.specialist_run?.project?.name ?? 'General'
      const notification = new Notification('Difqo needs you', {
        body: [project, goal.milestone?.title, reason].filter(Boolean).join(' · '),
        tag: alertKey(item),
      })
      notification.onclick = () => {
        window.focus()
        notification.close()
        inspect(goal)
      }
    }).catch(() => setError('Couldn’t show desktop alerts. Check your browser notification settings.'))
  }, [available, enabled, inspect, items, ready])

  async function toggle() {
    setChanging(true)
    setError('')
    try {
      if (enabled) {
        localStorage.removeItem(preference)
        setEnabled(false)
        return
      }
      if (await Notification.requestPermission() !== 'granted') {
        setError('Allow notifications for Difqo in your browser settings.')
        return
      }
      // The panel already shows the current backlog. Alert on new changes
      // after opting in rather than turning that backlog into notifications.
      await remember(items)
      localStorage.setItem(preference, 'yes')
      setEnabled(true)
    } catch {
      setError('Couldn’t update desktop alerts.')
    } finally {
      setChanging(false)
    }
  }

  return { available, changing, enabled, error, toggle }
}
