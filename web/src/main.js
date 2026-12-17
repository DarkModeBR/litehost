import { mount } from 'svelte'
import 'bootstrap-icons/font/bootstrap-icons.min.css'
import './app.css'
import App from './App.svelte'

export default mount(App, { target: document.getElementById('app') })
