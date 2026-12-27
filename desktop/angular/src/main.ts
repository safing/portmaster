import { enableProdMode, importProvidersFrom } from '@angular/core';
import { platformBrowserDynamic } from '@angular/platform-browser-dynamic';

import { AppModule } from './app/app.module';
import { environment } from './environments/environment';
import { INTEGRATION_SERVICE, integrationServiceFactory } from './app/integration';
import { bootstrapApplication } from '@angular/platform-browser';
import { PromptEntryPointComponent } from './app/prompt-entrypoint/prompt-entrypoint';
import { provideHttpClient } from '@angular/common/http';
import { provideRouter } from '@angular/router';
import { PortmasterAPIModule } from '@safing/portmaster-api';
import { NotificationsService } from './app/services';
import { TauriIntegrationService } from './app/integration/taur-app';

if (environment.production) {
  enableProdMode();
}

if (typeof (CSS as any)['registerProperty'] === 'function') {
  (CSS as any).registerProperty({
    name: '--lock-color',
    syntax: '*',
    inherits: true,
    initialValue: '10, 10, 10'
  })
}

function handleExternalResources(e: Event) {
  // TODO: 
  //    This code executes "openExternal()" when any "<a />" element in the app is clicked.
  //    This could potentially be a security issue.
  //    We should consider restricting this to only external links that belong to a certain domain (e.g., https://safing.io).
  
  // get click target
  let target: HTMLElement | null = e.target as HTMLElement;
    
  // traverse until we reach element "<a />"
  while (!!target && target.tagName !== "A") {
    target = target.parentElement;
  }

  if (!!target) {
    let href = target.getAttribute("href");
    if (href?.startsWith("blob")) {
      return
    }

    if (!!href && !href.includes(location.hostname)) {
      e.preventDefault();

      integrationServiceFactory().openExternal(href);
    }
  }
}

if (document.addEventListener) {
  document.addEventListener("click", handleExternalResources);
}

// load the font file but make sure to use the slimfix version
// windows.
{
  // we cannot use document.writeXX here as it's not allowed to
  // write to Document from an async loaded script.

  let linkTag = document.createElement("link");
  linkTag.rel = "stylesheet";
  linkTag.href = "/assets/fonts/roboto.css";
  if (navigator.platform.startsWith("Win")) {
    linkTag.href = "/assets/fonts/roboto-slimfix.css"
  }

  document.head.appendChild(linkTag);
}


// On Windows, Tauri injects its API while the page is already loading, so a fast
// start can run before it exists: the app would then take itself for a normal
// browser tab, and never show its window. window.ipc is always there in time.
async function tauriReady(): Promise<void> {
  const giveUp = Date.now() + 5000;
  while ('ipc' in window && !('__TAURI__' in window) && Date.now() < giveUp) {
    await new Promise(resolve => setTimeout(resolve, 10));
  }
}

if (location.pathname !== "/prompt" && location.pathname !== "/ui/modules/portmaster/prompt") {
  // bootstrap our normal application
  tauriReady()
    .then(() => platformBrowserDynamic().bootstrapModule(AppModule))
    .catch(err => console.error(err));

} else {
  // bootstrap the prompt interface
  console.log("[INFO] Bootstrapping prompt entry point.");
  tauriReady().then(() => bootstrapApplication(PromptEntryPointComponent, {
    providers: [
      provideHttpClient(),
      importProvidersFrom(PortmasterAPIModule.forRoot({
        websocketAPI: environment.portAPI,
        httpAPI: environment.httpAPI
      })),
      NotificationsService,
      {
        provide: INTEGRATION_SERVICE,
        useClass: TauriIntegrationService
      }
    ],
  })).catch(err => console.error(err));
}
