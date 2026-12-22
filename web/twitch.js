const twitchMessages = {
  invalid: 'Проверьте Client ID. Для смены аккаунта сначала отключите Twitch.',
  expired: 'Срок входа истёк. Нажмите «Войти через Twitch» ещё раз.',
  denied: 'Вы отменили вход или Twitch отказал в доступе.',
  exchange: 'Не удалось войти. Проверьте Client ID, тип Public и адрес возврата в Twitch.',
  network: 'Twitch не отвечает. Open Stream Dashboard повторит проверку автоматически.',
  storage: 'Не удалось прочитать или сохранить вход. Проверьте доступ к папке Open Stream Dashboard.',
  local: 'Вход удалён на компьютере. Отзовите доступ в Twitch → Настройки → Подключения.',
  logout: 'Twitch отключён.'
}

const twitchStatus = document.querySelector('#twitch-status')
const clientId = document.querySelector('#client-id')
let result = location.hash.slice(1)
if (result) history.replaceState(null, '', '/')

async function showTwitch() {
  try {
    const response = await fetch('/twitch/status', { cache: 'no-store' })
    if (!response.ok) throw new Error(response.status)
    const data = await response.json()
    if (!clientId.value) clientId.value = data.clientId
    document.querySelector('#help').open = !clientId.value
    document.querySelector('#twitch-login').hidden = data.session
    document.querySelector('#twitch-logout').hidden = !data.session
    const message = twitchMessages[result] || twitchMessages[data.problem]
    twitchStatus.textContent = message || (data.login ? 'Подключён канал @' + data.login : 'Twitch не подключён.')
    result = ''
    if (data.session) setTimeout(showTwitch, 30000)
  } catch {
    twitchStatus.textContent = 'Панель недоступна. Проверьте, запущен ли Open Stream Dashboard, и обновите страницу.'
  }
}
showTwitch()
