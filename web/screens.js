(() => {
  const screenSelect = document.querySelector('#screen-select')
  const screenNew = document.querySelector('#screen-new')
  const screenDelete = document.querySelector('#screen-delete')
  const overlayUrl = document.querySelector('#overlay-url')
  const previewFrame = document.querySelector('#preview-frame')

  const screenForm = document.querySelector('#screen-form')
  const screenName = document.querySelector('#screen-name')
  const screenTheme = document.querySelector('#screen-theme')
  const fontSize = document.querySelector('#font-size')
  const lineHeight = document.querySelector('#screen-line-height')
  const maxMessages = document.querySelector('#screen-max-messages')
  const fadeSeconds = document.querySelector('#screen-fade-seconds')
  const highlightRoles = document.querySelector('#screen-highlight-roles')
  const showBadges = document.querySelector('#screen-show-badges')
  const showTimestamps = document.querySelector('#screen-show-timestamps')
  const showEvents = document.querySelector('#screen-show-events')
  const hideBots = document.querySelector('#screen-hide-bots')
  const emoteScale = document.querySelector('#screen-emote-scale')
  const emoteTwitch = document.querySelector('#screen-emote-twitch')
  const emote7tv = document.querySelector('#screen-emote-7tv')
  const emoteBttv = document.querySelector('#screen-emote-bttv')
  const emoteFfz = document.querySelector('#screen-emote-ffz')
  const screenSave = document.querySelector('#screen-save')
  const settingsStatus = document.querySelector('#settings-status')

  const emotesSummary = document.querySelector('#emotes-summary')
  const emotesRefresh = document.querySelector('#emotes-refresh')
  const emotesStatus = document.querySelector('#emotes-status')

  const themesList = document.querySelector('#themes-list')
  const themeZipForm = document.querySelector('#theme-zip-form')
  const themeZipSlug = document.querySelector('#theme-zip-slug')
  const themeZipName = document.querySelector('#theme-zip-name')
  const themeZipFile = document.querySelector('#theme-zip-file')
  const themeFolderForm = document.querySelector('#theme-folder-form')
  const themeFolderSlug = document.querySelector('#theme-folder-slug')
  const themeFolderName = document.querySelector('#theme-folder-name')
  const themeFolderPath = document.querySelector('#theme-folder-path')
  const themesStatus = document.querySelector('#themes-status')

  let screens = []
  let themes = []
  let activeId = 'default'
  let deleteConfirmArmed = false
  let deleteConfirmTimer = null
  const themeDeleteArmed = new Map()

  function resetDeleteConfirm() {
    deleteConfirmArmed = false
    screenDelete.classList.remove('is-confirm')
    screenDelete.textContent = 'Удалить экран'
    if (deleteConfirmTimer) {
      clearTimeout(deleteConfirmTimer)
      deleteConfirmTimer = null
    }
  }

  function renderThemeSelect(selectedTheme) {
    const builtIns = themes.filter(item => item.builtIn)
    const customs = themes.filter(item => !item.builtIn)
    screenTheme.replaceChildren()

    if (builtIns.length) {
      const group = document.createElement('optgroup')
      group.label = 'Встроенные'
      for (const t of builtIns) {
        const opt = document.createElement('option')
        opt.value = t.id
        opt.textContent = t.name
        group.append(opt)
      }
      screenTheme.append(group)
    }

    if (customs.length) {
      const group = document.createElement('optgroup')
      group.label = 'Пользовательские'
      for (const t of customs) {
        const opt = document.createElement('option')
        opt.value = t.id
        opt.textContent = t.name
        group.append(opt)
      }
      screenTheme.append(group)
    }

    if (selectedTheme && Array.from(screenTheme.options).some(opt => opt.value === selectedTheme)) {
      screenTheme.value = selectedTheme
    } else if (screenTheme.options.length > 0) {
      screenTheme.selectedIndex = 0
    }
  }

  function renderCustomThemesList() {
    themesList.replaceChildren()
    const customs = themes.filter(item => !item.builtIn)
    if (customs.length === 0) {
      const empty = document.createElement('li')
      empty.className = 'history-empty'
      empty.textContent = 'Пользовательские темы пока не загружены.'
      themesList.append(empty)
      return
    }
    for (const t of customs) {
      const item = document.createElement('li')
      item.className = 'theme-item'
      const meta = document.createElement('div')
      meta.className = 'theme-meta'
      const title = document.createElement('strong')
      title.textContent = t.name
      const slug = document.createElement('span')
      slug.className = 'theme-slug'
      slug.textContent = t.description ? `${t.id} · ${t.description}` : t.id
      meta.append(title, slug)

      const remove = document.createElement('button')
      remove.type = 'button'
      remove.className = 'button-danger'
      remove.textContent = 'Удалить'
      remove.addEventListener('click', async () => {
        if (!themeDeleteArmed.get(t.id)) {
          themeDeleteArmed.set(t.id, true)
          remove.classList.add('is-confirm')
          remove.textContent = 'Точно удалить?'
          themesStatus.textContent = `Нажмите ещё раз, чтобы удалить тему «${t.name}» (экраны вернутся на Классическую).`
          setTimeout(() => {
            themeDeleteArmed.delete(t.id)
            remove.classList.remove('is-confirm')
            remove.textContent = 'Удалить'
          }, 5000)
          return
        }
        themeDeleteArmed.delete(t.id)
        remove.disabled = true
        themesStatus.textContent = ''
        try {
          const response = await fetch(`/themes/${encodeURIComponent(t.id)}`, { method: 'DELETE' })
          if (!response.ok) throw new Error(response.status)
          themesStatus.textContent = `Тема «${t.name}» удалена.`
          await Promise.all([loadThemes(), loadScreens()])
        } catch {
          themesStatus.textContent = 'Не удалось удалить тему.'
          remove.disabled = false
        }
      })

      item.append(meta, remove)
      themesList.append(item)
    }
  }

  function renderScreenOptions() {
    screenSelect.replaceChildren()
    for (const sc of screens) {
      const opt = document.createElement('option')
      opt.value = sc.id
      opt.textContent = sc.id === 'default' ? `${sc.name} (default)` : sc.name
      screenSelect.append(opt)
    }
    if (screens.some(sc => sc.id === activeId)) {
      screenSelect.value = activeId
    } else if (screens.length > 0) {
      activeId = screens[0].id
      screenSelect.value = activeId
    }
  }

  function fillScreenForm(sc) {
    if (!sc) return
    screenName.value = sc.name
    renderThemeSelect(sc.theme)
    fontSize.value = sc.fontSize
    lineHeight.value = sc.lineHeight
    maxMessages.value = sc.maxMessages
    fadeSeconds.value = sc.fadeSeconds
    highlightRoles.checked = Boolean(sc.highlightRoles)
    showBadges.checked = Boolean(sc.showBadges)
    showTimestamps.checked = Boolean(sc.showTimestamps)
    showEvents.checked = Boolean(sc.showChannelEvents)
    hideBots.checked = Boolean(sc.hideBots)
    emoteScale.value = typeof sc.emoteScale === 'number' && Number.isFinite(sc.emoteScale) ? sc.emoteScale : 1
    emoteTwitch.checked = sc.showTwitchEmotes !== false
    emote7tv.checked = sc.show7tvEmotes !== false
    emoteBttv.checked = sc.showBttvEmotes !== false
    emoteFfz.checked = sc.showFfzEmotes !== false
    screenDelete.disabled = sc.id === 'default'

    const targetPath = `/overlay/chat/${encodeURIComponent(sc.id)}`
    overlayUrl.value = new URL(targetPath, location.href).href
    if (previewFrame.getAttribute('src') !== targetPath) {
      previewFrame.setAttribute('src', targetPath)
    }
  }

  function activeScreen() {
    return screens.find(sc => sc.id === activeId) || screens[0] || null
  }

  async function loadThemes() {
    try {
      const response = await fetch('/themes', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      themes = Array.isArray(data.themes) ? data.themes : []
      renderCustomThemesList()
      const cur = activeScreen()
      renderThemeSelect(cur ? cur.theme : 'classic')
    } catch {
      themesStatus.textContent = 'Не удалось загрузить список тем.'
    }
  }

  async function loadScreens(preferredId) {
    try {
      const response = await fetch('/chat/screens', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      const data = await response.json()
      screens = Array.isArray(data.screens) ? data.screens : []
      if (preferredId && screens.some(sc => sc.id === preferredId)) {
        activeId = preferredId
      } else if (!screens.some(sc => sc.id === activeId) && screens.length > 0) {
        activeId = screens[0].id
      }
      renderScreenOptions()
      fillScreenForm(activeScreen())
    } catch {
      settingsStatus.textContent = 'Не удалось загрузить экраны чата.'
    } finally {
      fontSize.disabled = false
      screenSave.disabled = screens.length === 0
    }
  }

  function renderEmoteSummary(cat) {
    if (!cat || typeof cat !== 'object' || !cat.providers) {
      emotesSummary.textContent = 'Статус каталога недоступен.'
      return
    }
    const labels = [['7tv', '7TV'], ['bttv', 'BTTV'], ['ffz', 'FFZ']]
    const parts = labels.map(([key, label]) => {
      const st = cat.providers[key]
      if (!st) return `${label}: 0`
      return st.error ? `${label}: ${st.count} (ошибка: ${st.error})` : `${label}: ${st.count}`
    })
    const total = Array.isArray(cat.emotes) ? cat.emotes.length : 0
    emotesSummary.textContent = `Всего в кэше: ${total} · ${parts.join(' · ')}`
  }

  async function loadEmoteCatalog() {
    try {
      const response = await fetch('/emotes/catalog', { cache: 'no-store' })
      if (!response.ok) throw new Error(response.status)
      renderEmoteSummary(await response.json())
    } catch {
      emotesSummary.textContent = 'Не удалось загрузить каталог эмоутов.'
    }
  }

  emotesRefresh.addEventListener('click', async () => {
    emotesRefresh.disabled = true
    emotesStatus.textContent = 'Обновляем каталог…'
    try {
      const response = await fetch('/emotes/refresh', { method: 'POST' })
      if (!response.ok) throw new Error(response.status)
      renderEmoteSummary(await response.json())
      emotesStatus.textContent = 'Каталог эмоутов обновлён.'
    } catch {
      emotesStatus.textContent = 'Не удалось обновить каталог эмоутов.'
    } finally {
      emotesRefresh.disabled = false
    }
  })

  screenSelect.addEventListener('change', () => {
    resetDeleteConfirm()
    activeId = screenSelect.value
    settingsStatus.textContent = ''
    fillScreenForm(activeScreen())
  })

  screenNew.addEventListener('click', async () => {
    resetDeleteConfirm()
    screenNew.disabled = true
    settingsStatus.textContent = ''
    try {
      const nextNum = screens.length + 1
      const response = await fetch('/chat/screens', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: `Экран ${nextNum}`,
          theme: 'classic',
          fontSize: 20,
          lineHeight: 1.4,
          maxMessages: 20,
          fadeSeconds: 0,
          highlightRoles: true,
          showBadges: true,
          showTimestamps: false,
          showChannelEvents: true,
          hideBots: true,
          showTwitchEmotes: true,
          show7tvEmotes: true,
          showBttvEmotes: true,
          showFfzEmotes: true,
          emoteScale: 1
        })
      })
      if (!response.ok) throw new Error(response.status)
      const created = await response.json()
      await loadScreens(created.id)
      settingsStatus.textContent = `Создан экран «${created.name}».`
    } catch {
      settingsStatus.textContent = 'Не удалось создать экран чата.'
    } finally {
      screenNew.disabled = false
    }
  })

  screenDelete.addEventListener('click', async () => {
    const sc = activeScreen()
    if (!sc || sc.id === 'default') return
    if (!deleteConfirmArmed) {
      deleteConfirmArmed = true
      screenDelete.classList.add('is-confirm')
      screenDelete.textContent = 'Точно удалить?'
      settingsStatus.textContent = `Нажмите ещё раз, чтобы удалить экран «${sc.name}».`
      deleteConfirmTimer = setTimeout(resetDeleteConfirm, 5000)
      return
    }
    resetDeleteConfirm()
    screenDelete.disabled = true
    settingsStatus.textContent = ''
    try {
      const response = await fetch(`/chat/screens/${encodeURIComponent(sc.id)}`, { method: 'DELETE' })
      if (!response.ok) throw new Error(response.status)
      await loadScreens('default')
      settingsStatus.textContent = `Экран «${sc.name}» удалён.`
    } catch {
      settingsStatus.textContent = 'Не удалось удалить экран чата.'
      screenDelete.disabled = false
    }
  })

  screenForm.addEventListener('submit', async event => {
    event.preventDefault()
    const sc = activeScreen()
    if (!sc) return
    screenSave.disabled = true
    settingsStatus.textContent = ''
    try {
      const response = await fetch(`/chat/screens/${encodeURIComponent(sc.id)}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          name: screenName.value,
          theme: screenTheme.value,
          fontSize: Number(fontSize.value),
          lineHeight: Number(lineHeight.value),
          maxMessages: Number(maxMessages.value),
          fadeSeconds: Number(fadeSeconds.value),
          highlightRoles: highlightRoles.checked,
          showBadges: showBadges.checked,
          showTimestamps: showTimestamps.checked,
          showChannelEvents: showEvents.checked,
          hideBots: hideBots.checked,
          showTwitchEmotes: emoteTwitch.checked,
          show7tvEmotes: emote7tv.checked,
          showBttvEmotes: emoteBttv.checked,
          showFfzEmotes: emoteFfz.checked,
          emoteScale: Number(emoteScale.value)
        })
      })
      if (!response.ok) {
        const msg = (await response.text()).trim()
        throw new Error(msg || String(response.status))
      }
      const updated = await response.json()
      const idx = screens.findIndex(item => item.id === updated.id)
      if (idx >= 0) screens[idx] = updated
      renderScreenOptions()
      fillScreenForm(updated)
      settingsStatus.textContent = 'Настройки экрана сохранены.'
    } catch (error) {
      settingsStatus.textContent = `Не удалось сохранить экран: ${error.message || 'проверьте значения'}.`
    } finally {
      screenSave.disabled = false
    }
  })

  themeZipForm.addEventListener('submit', async event => {
    event.preventDefault()
    const file = themeZipFile.files && themeZipFile.files[0]
    if (!file) {
      themesStatus.textContent = 'Выберите ZIP-архив темы.'
      return
    }
    const button = themeZipForm.querySelector('button')
    button.disabled = true
    themesStatus.textContent = ''
    try {
      const formData = new FormData()
      if (themeZipSlug.value.trim()) formData.append('slug', themeZipSlug.value.trim())
      if (themeZipName.value.trim()) formData.append('name', themeZipName.value.trim())
      formData.append('file', file)
      const response = await fetch('/themes', { method: 'POST', body: formData })
      if (!response.ok) {
        const msg = (await response.text()).trim()
        throw new Error(msg || String(response.status))
      }
      const created = await response.json()
      themeZipForm.reset()
      await loadThemes()
      themesStatus.textContent = `Тема «${created.name}» (${created.id}) загружена.`
    } catch (error) {
      themesStatus.textContent = `Ошибка загрузки ZIP: ${error.message || 'проверьте архив'}.`
    } finally {
      button.disabled = false
    }
  })

  themeFolderForm.addEventListener('submit', async event => {
    event.preventDefault()
    const button = themeFolderForm.querySelector('button')
    button.disabled = true
    themesStatus.textContent = ''
    try {
      const response = await fetch('/themes', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          slug: themeFolderSlug.value.trim(),
          name: themeFolderName.value.trim(),
          folderPath: themeFolderPath.value.trim()
        })
      })
      if (!response.ok) {
        const msg = (await response.text()).trim()
        throw new Error(msg || String(response.status))
      }
      const created = await response.json()
      themeFolderForm.reset()
      await loadThemes()
      themesStatus.textContent = `Тема «${created.name}» (${created.id}) импортирована.`
    } catch (error) {
      themesStatus.textContent = `Ошибка импорта папки: ${error.message || 'проверьте путь'}.`
    } finally {
      button.disabled = false
    }
  })

  Promise.all([loadThemes(), loadScreens('default'), loadEmoteCatalog()])
})()
