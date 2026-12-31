(() => {
  const filterForm = document.querySelector('#dh-filters')
  const windowSelect = document.querySelector('#dh-window')
  const providerSelect = document.querySelector('#dh-provider')
  const currencySelect = document.querySelector('#dh-currency')
  const queryInput = document.querySelector('#dh-q')
  const includeExcludedBox = document.querySelector('#dh-include-excluded')
  const includeGiftsBox = document.querySelector('#dh-include-gifts')
  const refreshBtn = document.querySelector('#dh-refresh')
  const exportBtn = document.querySelector('#dh-export')

  const kpiTotal = document.querySelector('#dh-kpi-total')
  const kpiCount = document.querySelector('#dh-kpi-count')
  const kpiAvg = document.querySelector('#dh-kpi-avg')
  const kpiLargest = document.querySelector('#dh-kpi-largest')
  const kpiLargestSub = document.querySelector('#dh-kpi-largest-sub')
  const byProviderList = document.querySelector('#dh-by-provider')
  const byDayList = document.querySelector('#dh-by-day')

  const streamStatus = document.querySelector('#dh-stream-status')
  const streamTitleInput = document.querySelector('#dh-stream-title')
  const streamStartBtn = document.querySelector('#dh-stream-start')
  const streamEndBtn = document.querySelector('#dh-stream-end')
  const streamsList = document.querySelector('#dh-streams-list')

  const manualForm = document.querySelector('#dh-manual-form')
  const manualDonor = document.querySelector('#dh-manual-donor')
  const manualAmount = document.querySelector('#dh-manual-amount')
  const manualCurrency = document.querySelector('#dh-manual-currency')
  const manualMessage = document.querySelector('#dh-manual-message')
  const manualDate = document.querySelector('#dh-manual-date')
  const manualStatus = document.querySelector('#dh-manual-status')

  const listMeta = document.querySelector('#dh-list-meta')
  const listEl = document.querySelector('#dh-list')
  const moreBtn = document.querySelector('#dh-more')
  const statusEl = document.querySelector('#dh-status')

  const aliasForm = document.querySelector('#dh-alias-form')
  const aliasInput = document.querySelector('#dh-alias-input')
  const aliasCanonInput = document.querySelector('#dh-alias-canon')
  const aliasStatus = document.querySelector('#dh-alias-status')
  const aliasList = document.querySelector('#dh-alias-list')

  const flagForm = document.querySelector('#dh-flag-form')
  const flagDonorInput = document.querySelector('#dh-flag-donor')
  const flagNoteInput = document.querySelector('#dh-flag-note')
  const flagStatus = document.querySelector('#dh-flag-status')
  const flagList = document.querySelector('#dh-flag-list')

  if (!filterForm) return

  const pageSize = 50
  let offset = 0
  let loadedItems = []

  function clearEl(el) {
    while (el.firstChild) el.removeChild(el.firstChild)
  }

  function makeBadge(text, cls) {
    const span = document.createElement('span')
    span.className = cls ? `don-badge ${cls}` : 'don-badge'
    span.textContent = text
    return span
  }

  function formatShortDate(iso) {
    if (!iso) return ''
    const d = new Date(iso)
    if (Number.isNaN(d.getTime())) return iso
    return d.toLocaleString('ru-RU', { dateStyle: 'short', timeStyle: 'short' })
  }

  function buildFilterParams(includePaging) {
    const p = new URLSearchParams()
    p.set('window', windowSelect.value || 'all')
    if (providerSelect.value) p.set('provider', providerSelect.value)
    if (currencySelect.value) p.set('currency', currencySelect.value)
    if (queryInput.value.trim()) p.set('q', queryInput.value.trim())
    p.set('includeExcluded', includeExcludedBox.checked ? 'true' : 'false')
    p.set('includeGifts', includeGiftsBox.checked ? 'true' : 'false')
    if (includePaging) {
      p.set('limit', String(pageSize))
      p.set('offset', String(offset))
    }
    return p
  }

  function renderSummary(summary) {
    const s = summary || {}
    kpiTotal.textContent = s.formattedTotal || '0 ₽'
    kpiCount.textContent = String(s.count || 0)
    kpiAvg.textContent = s.formattedAverage || '0 ₽'
    kpiLargest.textContent = s.formattedLargest || '0 ₽'
    kpiLargestSub.textContent = s.largestDonor ? `от ${s.largestDonor} · уникальных: ${s.uniqueDonors || 0}` : `уникальных: ${s.uniqueDonors || 0}`

    clearEl(byProviderList)
    const provs = Array.isArray(s.byProvider) ? s.byProvider : []
    if (!provs.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Нет данных за период.'
      byProviderList.appendChild(li)
    } else {
      for (const row of provs) {
        const li = document.createElement('li')
        li.className = 'dh-breakdown-row'
        const lbl = document.createElement('span')
        lbl.textContent = `${row.label} (${row.count})`
        const val = document.createElement('strong')
        val.textContent = row.formattedTotal || '0'
        li.append(lbl, val)
        byProviderList.appendChild(li)
      }
    }

    clearEl(byDayList)
    const days = Array.isArray(s.byDay) ? s.byDay : []
    if (!days.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Нет данных за период.'
      byDayList.appendChild(li)
    } else {
      for (const row of days.slice(0, 14)) {
        const li = document.createElement('li')
        li.className = 'dh-breakdown-row'
        const lbl = document.createElement('span')
        lbl.textContent = `${row.date} (${row.count})`
        const val = document.createElement('strong')
        val.textContent = row.formattedTotal || '0'
        li.append(lbl, val)
        byDayList.appendChild(li)
      }
    }
  }

  function renderStreams(streamsSnap) {
    const snap = streamsSnap || {}
    if (snap.active) {
      const label = snap.active.title ? `«${snap.active.title}» ` : ''
      streamStatus.textContent = `Активен ручной стрим ${label}(с ${formatShortDate(snap.active.startedAt)}).`
      streamEndBtn.disabled = false
    } else {
      streamStatus.textContent = snap.effectiveStart
        ? `Ручной стрим не запущен. Последняя граница окна «Текущий стрим»: ${formatShortDate(snap.effectiveStart)}.`
        : 'Ручной стрим не запущен.'
      streamEndBtn.disabled = true
    }
    clearEl(streamsList)
    const list = Array.isArray(snap.streams) ? snap.streams : []
    if (!list.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Ручных маркеров стрима пока нет.'
      streamsList.appendChild(li)
      return
    }
    for (const st of list.slice(0, 5)) {
      const li = document.createElement('li')
      li.className = 'dh-breakdown-row'
      const lbl = document.createElement('span')
      lbl.textContent = `${st.title || 'Без названия'} · ${formatShortDate(st.startedAt)}`
      const badge = makeBadge(st.active ? 'в эфире' : formatShortDate(st.endedAt), st.active ? 'is-ok' : '')
      li.append(lbl, badge)
      streamsList.appendChild(li)
    }
  }

  function renderItems(items, total, hasMore) {
    clearEl(listEl)
    listMeta.textContent = `Показано: ${items.length} из ${total}`
    moreBtn.hidden = !hasMore
    if (!items.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Донатов по выбранным фильтрам не найдено.'
      listEl.appendChild(li)
      return
    }
    for (const item of items) {
      const li = document.createElement('li')
      li.className = item.excluded ? 'dh-item is-excluded' : 'dh-item'

      const head = document.createElement('div')
      head.className = 'row'
      head.style.justifyContent = 'space-between'

      const left = document.createElement('div')
      left.className = 'row'
      const nameEl = document.createElement('strong')
      nameEl.textContent = item.donorName || 'Аноним'
      left.appendChild(nameEl)
      if (item.canonicalDonor && item.canonicalDonor.toLowerCase() !== (item.donorName || '').toLowerCase()) {
        left.appendChild(makeBadge(`→ ${item.canonicalDonor}`, 'is-ok'))
      }
      left.appendChild(makeBadge(item.provider === 'manual' ? 'вручную' : item.provider, ''))
      if (item.isGift) left.appendChild(makeBadge('подарок', 'is-warn'))
      if (item.isHidden) left.appendChild(makeBadge('скрыт в топах', 'is-warn'))
      if (item.excluded) left.appendChild(makeBadge('исключён', 'is-err'))

      const amtEl = document.createElement('strong')
      amtEl.textContent = item.formattedAmount || `${item.amount} ${item.currency}`
      head.append(left, amtEl)
      li.appendChild(head)

      if (item.message) {
        const msg = document.createElement('span')
        msg.textContent = item.message
        li.appendChild(msg)
      }

      const foot = document.createElement('div')
      foot.className = 'row'
      foot.style.justifyContent = 'space-between'
      const dt = document.createElement('span')
      dt.className = 'meta'
      dt.style.margin = '0'
      dt.textContent = formatShortDate(item.createdAt)

      const actions = document.createElement('div')
      actions.className = 'row'

      const toggleExclude = document.createElement('button')
      toggleExclude.type = 'button'
      toggleExclude.className = 'chip-btn'
      toggleExclude.textContent = item.excluded ? 'Вернуть' : 'Исключить'
      toggleExclude.addEventListener('click', async () => {
        toggleExclude.disabled = true
        try {
          const resp = await fetch(`/donate/${encodeURIComponent(item.id)}`, {
            method: 'PATCH',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ excluded: !item.excluded })
          })
          if (!resp.ok) throw new Error(resp.status)
          statusEl.textContent = item.excluded ? 'Донат возвращён в расчёты.' : 'Донат исключён из расчётов.'
          await loadHistory(true)
        } catch {
          statusEl.textContent = 'Не удалось обновить статус доната.'
          toggleExclude.disabled = false
        }
      })

      const targetName = item.canonicalDonor || item.donorName || ''
      const toggleHide = document.createElement('button')
      toggleHide.type = 'button'
      toggleHide.className = 'chip-btn'
      toggleHide.textContent = item.isHidden ? 'Показать в топе' : 'Скрыть из топа'
      toggleHide.disabled = !targetName || targetName.toLowerCase() === 'аноним'
      toggleHide.addEventListener('click', async () => {
        toggleHide.disabled = true
        try {
          const resp = await fetch('/donate/flags', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ donorName: targetName, hidden: !item.isHidden })
          })
          if (!resp.ok) throw new Error(resp.status)
          flagStatus.textContent = item.isHidden ? `Донатер «${targetName}» возвращён в топы.` : `Донатер «${targetName}» скрыт из топов.`
          await loadHistory(true)
        } catch {
          flagStatus.textContent = 'Не удалось изменить видимость донатера.'
          toggleHide.disabled = false
        }
      })

      actions.append(toggleExclude, toggleHide)
      foot.append(dt, actions)
      li.appendChild(foot)
      listEl.appendChild(li)
    }
  }

  function renderAliases(aliases) {
    clearEl(aliasList)
    const list = Array.isArray(aliases) ? aliases : []
    if (!list.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Склеенных ников пока нет.'
      aliasList.appendChild(li)
      return
    }
    for (const a of list) {
      const li = document.createElement('li')
      li.className = 'alerts-rule-card'
      const row = document.createElement('div')
      row.className = 'row'
      row.style.justifyContent = 'space-between'
      const text = document.createElement('span')
      text.textContent = `${a.alias} → ${a.canonical}`
      const delBtn = document.createElement('button')
      delBtn.type = 'button'
      delBtn.className = 'chip-btn'
      delBtn.textContent = 'Удалить'
      delBtn.addEventListener('click', async () => {
        delBtn.disabled = true
        try {
          const resp = await fetch(`/donate/aliases/${encodeURIComponent(a.alias)}`, { method: 'DELETE' })
          if (!resp.ok) throw new Error(resp.status)
          aliasStatus.textContent = `Связь «${a.alias}» удалена.`
          await loadHistory(true)
        } catch {
          aliasStatus.textContent = 'Не удалось удалить связь.'
          delBtn.disabled = false
        }
      })
      row.append(text, delBtn)
      li.appendChild(row)
      aliasList.appendChild(li)
    }
  }

  function renderFlags(flags) {
    clearEl(flagList)
    const hidden = (Array.isArray(flags) ? flags : []).filter(f => f.hidden)
    if (!hidden.length) {
      const li = document.createElement('li')
      li.className = 'meta'
      li.textContent = 'Скрытых донатеров нет.'
      flagList.appendChild(li)
      return
    }
    for (const f of hidden) {
      const li = document.createElement('li')
      li.className = 'alerts-rule-card'
      const row = document.createElement('div')
      row.className = 'row'
      row.style.justifyContent = 'space-between'
      const text = document.createElement('span')
      text.textContent = f.note ? `${f.donorName} (${f.note})` : f.donorName
      const btn = document.createElement('button')
      btn.type = 'button'
      btn.className = 'chip-btn'
      btn.textContent = 'Вернуть в топ'
      btn.addEventListener('click', async () => {
        btn.disabled = true
        try {
          const resp = await fetch('/donate/flags', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ donorName: f.donorName, hidden: false, note: '' })
          })
          if (!resp.ok) throw new Error(resp.status)
          flagStatus.textContent = `Донатер «${f.donorName}» возвращён в топы.`
          await loadHistory(true)
        } catch {
          flagStatus.textContent = 'Не удалось вернуть донатера.'
          btn.disabled = false
        }
      })
      row.append(text, btn)
      li.appendChild(row)
      flagList.appendChild(li)
    }
  }

  async function loadHistory(reset) {
    if (reset) {
      offset = 0
      loadedItems = []
    }
    try {
      const qs = buildFilterParams(true).toString()
      const resp = await fetch(`/donate/history?${qs}`, { cache: 'no-store' })
      if (!resp.ok) throw new Error(resp.status)
      const data = await resp.json()
      const items = Array.isArray(data.items) ? data.items : []
      loadedItems = reset ? items : loadedItems.concat(items)
      offset = loadedItems.length
      renderSummary(data.summary)
      renderStreams(data.streams)
      renderItems(loadedItems, Number(data.total) || 0, Boolean(data.hasMore))
      renderAliases(data.aliases)
      renderFlags(data.flags)
    } catch {
      statusEl.textContent = 'Не удалось загрузить историю донатов.'
    }
  }

  filterForm.addEventListener('submit', event => {
    event.preventDefault()
    loadHistory(true)
  })
  windowSelect.addEventListener('change', () => loadHistory(true))
  providerSelect.addEventListener('change', () => loadHistory(true))
  currencySelect.addEventListener('change', () => loadHistory(true))
  includeExcludedBox.addEventListener('change', () => loadHistory(true))
  includeGiftsBox.addEventListener('change', () => loadHistory(true))
  refreshBtn.addEventListener('click', () => loadHistory(true))
  moreBtn.addEventListener('click', () => loadHistory(false))

  exportBtn.addEventListener('click', () => {
    const qs = buildFilterParams(false).toString()
    const a = document.createElement('a')
    a.href = `/donate/export.csv?${qs}`
    a.download = 'donations-export.csv'
    document.body.appendChild(a)
    a.click()
    a.remove()
    statusEl.textContent = 'Запущено скачивание CSV.'
  })

  streamStartBtn.addEventListener('click', async () => {
    streamStartBtn.disabled = true
    try {
      const resp = await fetch('/donate/streams/start', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ title: streamTitleInput.value.trim() })
      })
      if (!resp.ok) throw new Error(await resp.text())
      streamTitleInput.value = ''
      statusEl.textContent = 'Ручной стрим начат.'
      await loadHistory(true)
    } catch (err) {
      statusEl.textContent = `Не удалось начать стрим: ${err.message || ''}`
    } finally {
      streamStartBtn.disabled = false
    }
  })

  streamEndBtn.addEventListener('click', async () => {
    streamEndBtn.disabled = true
    try {
      const resp = await fetch('/donate/streams/end', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({})
      })
      if (!resp.ok) throw new Error(await resp.text())
      statusEl.textContent = 'Ручной стрим завершён.'
      await loadHistory(true)
    } catch (err) {
      statusEl.textContent = `Не удалось завершить стрим: ${err.message || ''}`
    }
  })

  manualForm.addEventListener('submit', async event => {
    event.preventDefault()
    manualStatus.textContent = 'Сохраняем…'
    const payload = {
      donorName: manualDonor.value.trim(),
      amount: Number(manualAmount.value || 0),
      currency: manualCurrency.value,
      message: manualMessage.value.trim(),
      createdAt: manualDate ? manualDate.value.trim() : ''
    }
    try {
      const resp = await fetch('/donate/manual', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
      if (!resp.ok) throw new Error(await resp.text())
      manualDonor.value = ''
      manualAmount.value = ''
      manualMessage.value = ''
      if (manualDate) manualDate.value = ''
      manualStatus.textContent = 'Ручной донат добавлен.'
      await loadHistory(true)
    } catch (err) {
      manualStatus.textContent = `Ошибка: ${err.message || 'проверьте поля'}`
    }
  })

  aliasForm.addEventListener('submit', async event => {
    event.preventDefault()
    const aliases = aliasInput.value.split(',').map(s => s.trim()).filter(Boolean)
    const canonical = aliasCanonInput.value.trim()
    try {
      const resp = await fetch('/donate/aliases', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ aliases, canonical })
      })
      if (!resp.ok) throw new Error(await resp.text())
      aliasInput.value = ''
      aliasCanonInput.value = ''
      aliasStatus.textContent = `Ники объединены под именем «${canonical}».`
      await loadHistory(true)
    } catch (err) {
      aliasStatus.textContent = `Ошибка склейки: ${err.message || 'проверьте поля'}`
    }
  })

  flagForm.addEventListener('submit', async event => {
    event.preventDefault()
    const donorName = flagDonorInput.value.trim()
    const note = flagNoteInput.value.trim()
    try {
      const resp = await fetch('/donate/flags', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ donorName, hidden: true, note })
      })
      if (!resp.ok) throw new Error(await resp.text())
      flagDonorInput.value = ''
      flagNoteInput.value = ''
      flagStatus.textContent = `Донатер «${donorName}» скрыт из топов.`
      await loadHistory(true)
    } catch (err) {
      flagStatus.textContent = `Ошибка: ${err.message || 'проверьте поля'}`
    }
  })

  window.addEventListener('osd:sse', event => {
    const detail = event.detail
    if (!detail) return
    if (detail.topic === 'donation' || detail.topic === 'donatestats.updated' || detail.topic === 'donations.status') {
      const panel = document.querySelector('#panel-donatehistory')
      if (panel && !panel.hidden) {
        loadHistory(true)
      }
    }
  })

  window.addEventListener('osd:tab-change', event => {
    if (event.detail && event.detail.panelId === 'panel-donatehistory') {
      loadHistory(true)
    }
  })
})()
