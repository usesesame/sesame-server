import { mount } from 'svelte'
import App from './App.svelte'
import { applyPortalTheme, loadPortalTheme } from './lib/portal-theme'
import '../design/tokens.css'
import './dark-tokens.css'
import './app.css'

applyPortalTheme(loadPortalTheme())
mount(App, { target: document.getElementById('app')!, props: { initialPath: window.location.pathname } })
