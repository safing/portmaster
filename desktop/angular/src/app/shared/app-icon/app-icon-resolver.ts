import { Injectable, NgZone, inject, isDevMode } from '@angular/core';
import { AppProfile, AppProfileService, Process, deepClone } from '@safing/portmaster-api';
import { Observable, Subject, firstValueFrom, of } from 'rxjs';
import { catchError, map, switchMap, take } from 'rxjs/operators';
import { INTEGRATION_SERVICE, ProcessInfo } from 'src/app/integration';
import * as dataURLs from 'data-urls';

// Node ESM exposes the CommonJS parser as the default export.
const parseDataURL = (dataURLs as typeof dataURLs & { default?: typeof dataURLs }).default ?? dataURLs;

export interface ResolvedProfileIcon {
  key: string;
  filename: string;
}

export interface FailedProfileIcon {
  key: string;
  retryAfterMs: number;
}

export abstract class AppIconResolver {
  abstract readonly iconResolved$: Observable<ResolvedProfileIcon>;
  abstract readonly iconFailed$: Observable<FailedProfileIcon>;
  abstract resolveIcon(profile: Pick<AppProfile, 'Source' | 'ID'>): void;
  abstract observeVisibility(element: Element, onVisible: () => void): () => void;
  abstract scheduleRetry(delayMs: number, onRetry: () => void): () => void;
}

@Injectable()
export class DefaultIconResolver extends AppIconResolver {
  private readonly integration = inject(INTEGRATION_SERVICE);
  private readonly profileService = inject(AppProfileService);
  private readonly ngZone = inject(NgZone);

  private readonly maxConcurrent = 3;
  private readonly failureTtlMs = 5 * 60 * 1000;

  private inFlight = 0;
  private queue: Array<{ key: string; source: string; id: string }> = [];
  private queuedKeys = new Set<string>();
  private pendingKeys = new Set<string>();
  private failedAttempts = new Map<string, number>();

  private visibilityObserver: IntersectionObserver | null = null;
  private visibilityCallbacks = new Map<Element, () => void>();

  private readonly _iconResolved$ = new Subject<ResolvedProfileIcon>();
  readonly iconResolved$ = this._iconResolved$.asObservable();

  private readonly _iconFailed$ = new Subject<FailedProfileIcon>();
  readonly iconFailed$ = this._iconFailed$.asObservable();

  scheduleRetry(delayMs: number, onRetry: () => void): () => void {
    const timer = this.ngZone.runOutsideAngular(() => setTimeout(onRetry, delayMs));
    return () => clearTimeout(timer);
  }

  observeVisibility(element: Element, onVisible: () => void): () => void {
    if (
      typeof IntersectionObserver === 'undefined' ||
      typeof Element === 'undefined' ||
      !(element instanceof Element)
    ) {
      onVisible();
      return () => {
        // no-op cleanup
      };
    }

    if (!this.visibilityObserver) {
      this.ngZone.runOutsideAngular(() => {
        this.visibilityObserver = new IntersectionObserver(
          (entries) => {
            for (const entry of entries) {
              if (!entry.isIntersecting) {
                continue;
              }
              const target = entry.target;
              this.visibilityObserver?.unobserve(target);
              const cb = this.visibilityCallbacks.get(target);
              this.visibilityCallbacks.delete(target);
              cb?.();
            }
          },
          { rootMargin: '200px' }
        );
      });
    }

    this.visibilityCallbacks.set(element, onVisible);
    this.visibilityObserver?.observe(element);

    return () => {
      this.visibilityObserver?.unobserve(element);
      this.visibilityCallbacks.delete(element);
    };
  }

  resolveIcon({ Source: source, ID: id }: Pick<AppProfile, 'Source' | 'ID'>): void {
    const key = `${source}/${id}`;

    if (this.pendingKeys.has(key) || this.queuedKeys.has(key)) {
      if (isDevMode()) {
        console.log(`[icon:${key}] loading icon already in progress ...`);
      }
      return;
    }

    const lastFailure = this.failedAttempts.get(key);
    if (lastFailure !== undefined) {
      const retryAfterMs = Math.max(0, this.failureTtlMs - (Date.now() - lastFailure));
      if (retryAfterMs > 0) {
        this._iconFailed$.next({ key, retryAfterMs });
        return;
      }
    }

    this.queuedKeys.add(key);
    this.queue.push({ key, source, id });

    this.ngZone.runOutsideAngular(() => {
      this.drainQueue();
    });
  }

  private drainQueue(): void {
    while (this.inFlight < this.maxConcurrent && this.queue.length > 0) {
      const next = this.queue.shift();
      if (!next) {
        break;
      }
      this.queuedKeys.delete(next.key);
      this.pendingKeys.add(next.key);
      this.inFlight++;

      void this.runResolve(next.key, next.source, next.id)
        .catch(() => this.cacheFailure(next.key))
        .finally(() => {
          this.pendingKeys.delete(next.key);
          this.inFlight--;
          this.drainQueue();
        });
    }
  }

  private async runResolve(key: string, source: string, id: string): Promise<void> {
    const profile = await firstValueFrom(this.profileService.getAppProfile(source, id));
    if (profile.Icons?.length) {
      this.completeResolution(key, this.apiIconFilename(profile));
      return;
    }

    const processes = await firstValueFrom(
      this.profileService
        .getProcessesByProfile(profile)
        .pipe(catchError(() => of([] as Process[])))
    );

    const processInfos: ProcessInfo[] = [
      {
        execPath: profile.LinkedPath || '',
        cmdline: profile.PresentationPath || '',
        pid: -1,
        matchingPath: profile.PresentationPath || '',
      },
    ];

    processes?.forEach((process) => {
      // BUG: Portmaster sometimes returns a null entry, skip it here.
      if (!process) {
        return;
      }

      // insert at the beginning since the process data might reveal
      // better results than the profile one.
      processInfos.splice(0, 0, {
        execPath: process.Path,
        cmdline: process.CmdLine,
        pid: process.Pid,
        matchingPath: process.MatchingPath,
      });
    });

    for (const info of processInfos) {
      try {
        const filename = await this.loadAndSaveIcon(info, source, id);
        this.completeResolution(key, filename);
        return;
      } catch {
        // continue using the next one
      }
    }

    this.cacheFailure(key);
  }

  private cacheFailure(key: string): void {
    this.failedAttempts.set(key, Date.now());
    this._iconFailed$.next({ key, retryAfterMs: this.failureTtlMs });
  }

  private apiIconFilename(profile: AppProfile): string | undefined {
    const icon = profile.Icons?.[0];
    return icon?.Type === 'api' ? icon.Value : undefined;
  }

  private completeResolution(key: string, filename?: string): void {
    this.failedAttempts.delete(key);
    if (filename) {
      this.ngZone.run(() => this._iconResolved$.next({ key, filename }));
    }
  }

  private async loadAndSaveIcon(
    info: ProcessInfo,
    source: string,
    id: string
  ): Promise<string | undefined> {
    const icon = await this.integration.getAppIcon(info);

    const dataURL = parseDataURL(icon);
    if (!dataURL) {
      throw new Error('invalid data url');
    }
    const blob = new Blob([dataURL.body], {
      type: dataURL.mimeType.essence,
    });

    const body = await blob.arrayBuffer();

    const profile = await firstValueFrom(this.profileService.getAppProfile(source, id));
    if (profile.Icons?.length) {
      return this.apiIconFilename(profile);
    }

    const save$ = this.profileService.setProfileIcon(body, blob.type).pipe(
      switchMap(({ filename }) =>
        this.profileService.getAppProfile(source, id).pipe(
          take(1),
          switchMap((freshProfile) => {
            if (freshProfile.Icons?.length) {
              return of(this.apiIconFilename(freshProfile));
            }

            const updatedProfile = deepClone(freshProfile);
            updatedProfile.Icons = [{ Value: filename, Type: 'api', Source: 'ui' }];
            return this.profileService.saveProfile(updatedProfile).pipe(map(() => filename));
          })
        )
      )
    );
    return firstValueFrom(save$);
  }
}
