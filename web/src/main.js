import { createApp } from 'vue';
import './styles/app.css';

const entry = /^\/conversation\/?$/.test(window.location.pathname)
  ? import('./views/ConversationWorkspace.vue')
  : import('./App.vue');
entry.then(({ default: App }) => createApp(App).mount('#app'));
