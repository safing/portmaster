import { AppInfo, IntegrationService, PortmasterDir, ProcessInfo } from "./integration";
import { writeText } from '@tauri-apps/plugin-clipboard-manager';
import { open } from '@tauri-apps/plugin-shell';
import { listen, once } from '@tauri-apps/api/event';
import { invoke } from '@tauri-apps/api/core'
import { Window } from '@tauri-apps/api/window';

// Returns a new uuidv4. If crypto.randomUUID is not available it fals back to
// using Math.random(). While this is not as random as it should be it's still
// enough for our use-case here (which is just to generate a random response-id).
function uuid(): string {
  if (typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }

  // This one is not really random and not RFC compliant but serves enough for fallback
  // purposes if the UI is opened in a browser that does not yet support randomUUID
  console.warn('Using browser with lacking support for crypto.randomUUID()');

  return Date.now().toString(36) + Math.random().toString(36).substring(2);
}

function asyncInvoke<T>(method: string, args: object): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const eventId = uuid();

    const listenerPromise = once<T & { error: string }>(eventId, (event) => {
      if (typeof event.payload === 'object' && 'error' in event.payload) {
        reject(event.payload);
        return
      }

      resolve(event.payload);
    })

    // Only make the invoke call after the listener is registered
    listenerPromise.then(() => {
      invoke<string>(method, {
        ...args,
        responseId: eventId,
      }).catch((err: any) => {
        console.error("tauri:invoke rejected: ", method, args, err);
        reject(err)
      });
    })
  });
}

export type ServiceManagerStatus = 'Running' | 'Stopped' | 'NotFound' | 'unsupported service manager' | 'unsupported operating system';

export class TauriIntegrationService implements IntegrationService {
  writeToClipboard(text: string): Promise<void> {
    return writeText(text);
  }

  openExternal(pathOrUrl: string): Promise<void> {
    return open(pathOrUrl);
  }

  openDir(kind: PortmasterDir): Promise<void> {
    // The directory is resolved and opened on the Rust side (it is
    // requested from the core), so no path crosses the webview boundary.
    return invoke<void>('open_dir', { kind });
  }

  getAppInfo(info: ProcessInfo): Promise<AppInfo> {
    return asyncInvoke("get_app_info", {
      ...info,
    })
  }

  getAppIcon(info: ProcessInfo): Promise<string> {
    return this.getAppInfo(info)
      .then(info => info.icon_dataurl)
  }

  exitApp(): Promise<void> {
    return invoke<void>("close_dashboard");
  }

  // Tauri specific functions that are not defined in the IntegrationService interface.
  // to use those methods you must check if integration instanceof TauriIntegrationService.

  async shouldShow(): Promise<boolean> {
    try {
      const response = await invoke<string>("should_show");
      return response === "show";
    } catch (err) {
      console.error(err);
      return true;
    }
  }

  get_state(_: string): Promise<string> {
    return invoke<string>("get_state");
  }

  set_state(key: string, value: string): Promise<void> {
    return invoke<void>("set_state", {
      key,
      value
    })
  }

  getServiceManagerStatus(): Promise<ServiceManagerStatus> {
    return asyncInvoke("get_service_manager_status", {})
  }

  startService(): Promise<any> {
    return asyncInvoke("start_service", {});
  }

  onExitRequest(cb: () => void): () => void {
    let unlisten: () => void = () => undefined;

    listen('exit-requested', () => {
      cb();
    }).then(cleanup => {
      unlisten = cleanup;
    })

    return () => {
      unlisten();
    }
  }

  openApp() {
    Window.getByLabel("splash").then(splash => { splash?.close();});
    const current = Window.getCurrent()

    current.isVisible()
      .then(visible => {
        if (!visible) {
          current.show();
          current.setFocus();
        }
      });
  }
}
