import {
  ChangeDetectorRef,
  ElementRef,
  NgZone,
  createEnvironmentInjector,
  runInInjectionContext,
} from '@angular/core';
import { DomSanitizer } from '@angular/platform-browser';
import { AppProfile, AppProfileService, PortapiService } from '@safing/portmaster-api';
import { Observable, Subject, of, throwError } from 'rxjs';
import { INTEGRATION_SERVICE, IntegrationService } from 'src/app/integration';
import { AppIconComponent } from './app-icon';
import { AppIconResolver, DefaultIconResolver } from './app-icon-resolver';

function makeProfile(overrides: Partial<AppProfile> = {}): AppProfile {
  return {
    ID: 'app-1',
    Source: 'local',
    Name: 'Firefox',
    LinkedPath: '/usr/bin/firefox',
    PresentationPath: '/usr/bin/firefox',
    Fingerprints: [],
    Created: 1,
    LastEdited: 0,
    Description: '',
    Warning: '',
    WarningLastUpdated: '',
    Homepage: '',
    Icons: [
      {
        Type: 'api',
        Source: 'ui',
        Value: 'deadbeef.png',
      },
    ],
    Internal: false,
    SecurityLevel: 0,
    ...overrides,
  };
}

function makeFakeCdr(): ChangeDetectorRef & { markCalls: number; detectCalls: number } {
  const cdr = {
    markCalls: 0,
    detectCalls: 0,
    markForCheck() {
      cdr.markCalls++;
    },
    detectChanges() {
      cdr.detectCalls++;
    },
    detach() {
      // noop
    },
    checkNoChanges() {
      // noop
    },
    reattach() {
      // noop
    },
  };
  return cdr as unknown as ChangeDetectorRef & { markCalls: number; detectCalls: number };
}

function makeFakeSanitizer(): DomSanitizer {
  return {
    bypassSecurityTrustUrl: (v: string) => v,
  } as unknown as DomSanitizer;
}

describe('AppIconComponent', () => {
  let origRAF: typeof globalThis.requestAnimationFrame | undefined;
  let origCancelRAF: typeof globalThis.cancelAnimationFrame | undefined;
  let rafCalls: number;

  beforeEach(() => {
    origRAF = globalThis.requestAnimationFrame;
    origCancelRAF = globalThis.cancelAnimationFrame;
    rafCalls = 0;
    (globalThis as any).requestAnimationFrame = (cb: FrameRequestCallback) => {
      rafCalls++;
      cb(0);
      return rafCalls;
    };
    (globalThis as any).cancelAnimationFrame = () => {
      // noop
    };
  });

  afterEach(() => {
    (globalThis as any).requestAnimationFrame = origRAF;
    (globalThis as any).cancelAnimationFrame = origCancelRAF;
  });

  function createIconComponent(opts?: {
    watchAppProfile?: jasmine.Spy;
    resolver?: Partial<AppIconResolver>;
    portapiGet?: jasmine.Spy;
  }) {
    const watchAppProfile =
      opts?.watchAppProfile ??
      jasmine.createSpy('watchAppProfile').and.returnValue(of(makeProfile()));
    const portapiGet =
      opts?.portapiGet ?? jasmine.createSpy('get').and.returnValue(of({ iconData: '' }));
    const resolver = {
      resolveIcon: jasmine.createSpy('resolveIcon'),
      iconResolved$: new Subject<{ key: string; filename: string }>(),
      observeVisibility: jasmine.createSpy('observeVisibility').and.returnValue(() => {
        // noop
      }),
      ...opts?.resolver,
    };

    const profileService = {
      watchAppProfile,
    } as unknown as AppProfileService;
    const portapi = {
      get: portapiGet,
    } as unknown as PortapiService;
    const cdr = makeFakeCdr();
    const parentCdr = makeFakeCdr();
    const sanitizer = makeFakeSanitizer();
    const elementRef = new ElementRef({} as HTMLElement);

    const injector = createEnvironmentInjector(
      [
        { provide: AppIconResolver, useValue: resolver },
        { provide: ElementRef, useValue: elementRef },
      ],
      null as any
    );

    const comp = runInInjectionContext(
      injector,
      () =>
        new AppIconComponent(
          profileService,
          cdr,
          portapi,
          parentCdr,
          sanitizer,
          'http://127.0.0.1:817/api'
        )
    );

    return { comp, watchAppProfile, portapiGet, resolver, cdr, parentCdr };
  }

  it('does not schedule requestAnimationFrame on init', () => {
    const { comp } = createIconComponent();
    comp.profile = makeProfile();
    comp.ngOnInit();

    expect(rafCalls).toBe(0);
    comp.ngOnDestroy();
  });

  it('uses Icons directly from full AppProfile without calling watchAppProfile', () => {
    const { comp, watchAppProfile } = createIconComponent();
    comp.profile = makeProfile({
      ID: 'app-direct',
      Icons: [{ Type: 'api', Source: 'ui', Value: 'abc123.png' }],
    });
    comp.ngOnInit();

    expect(watchAppProfile).not.toHaveBeenCalled();
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/abc123.png');
    comp.ngOnDestroy();
  });

  it('updates icon when the same profile ID receives updated Icons', () => {
    const { comp } = createIconComponent();
    comp.profile = makeProfile({ ID: 'same-id', Icons: [] });
    comp.ngOnInit();
    expect(comp.src).toBe('');

    comp.profile = makeProfile({
      ID: 'same-id',
      Icons: [{ Type: 'api', Source: 'ui', Value: 'newicon.png' }],
    });

    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/newicon.png');
    comp.ngOnDestroy();
  });

  it('falls back to watchAppProfile when passed a partial IDandName or string without Icons', () => {
    const remoteProfile = makeProfile({
      ID: 'remote-1',
      Icons: [{ Type: 'api', Source: 'ui', Value: 'remote.png' }],
    });
    const watchSpy = jasmine.createSpy('watchAppProfile').and.returnValue(of(remoteProfile));
    const { comp } = createIconComponent({ watchAppProfile: watchSpy });

    comp.profile = 'local/remote-1';
    comp.ngOnInit();

    expect(watchSpy).toHaveBeenCalledWith('local', 'remote-1');
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/remote.png');
    comp.ngOnDestroy();
  });

  it('defers resolveIcon until visible and updates src when iconResolved$ emits', () => {
    let triggerVisible: (() => void) | null = null;
    const iconResolved$ = new Subject<{ key: string; filename: string }>();
    const observeVisibility = jasmine
      .createSpy('observeVisibility')
      .and.callFake((_el: Element, cb: () => void) => {
        triggerVisible = cb;
        return () => {
          // noop
        };
      });
    const resolveIcon = jasmine.createSpy('resolveIcon');

    const { comp, watchAppProfile } = createIconComponent({
      resolver: {
        resolveIcon,
        iconResolved$,
        observeVisibility,
      } as any,
    });

    comp.profile = makeProfile({ ID: 'lazy-app', Icons: [] });
    comp.ngOnInit();

    expect(watchAppProfile).not.toHaveBeenCalled();
    expect(observeVisibility).toHaveBeenCalled();
    expect(resolveIcon).not.toHaveBeenCalled();

    // Simulate scrolling into view
    expect(triggerVisible).not.toBeNull();
    if (triggerVisible) {
      (triggerVisible as () => void)();
    }
    expect(resolveIcon).toHaveBeenCalledTimes(1);

    // Simulate resolver finishing and emitting the new icon filename
    iconResolved$.next({ key: 'local/lazy-app', filename: 'resolved.png' });
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/resolved.png');

    comp.ngOnDestroy();
  });
});

describe('DefaultIconResolver', () => {
  it('bounds concurrent resolutions, caches failures, handles errors, and runs outside Angular zone', async () => {
    let inFlight = 0;
    let maxInFlight = 0;
    let getProcessesCalls = 0;
    let outsideAngularCalls = 0;

    const deferreds: Array<() => void> = [];

    const profileService = {
      getProcessesByProfile: (p: AppProfile): Observable<any[]> => {
        getProcessesCalls++;
        if (p.ID === 'error-app') {
          return throwError(() => new Error('HTTP 500'));
        }
        return new Observable((observer) => {
          inFlight++;
          maxInFlight = Math.max(maxInFlight, inFlight);
          deferreds.push(() => {
            inFlight--;
            observer.next([]);
            observer.complete();
          });
        });
      },
      setProfileIcon: jasmine.createSpy('setProfileIcon').and.returnValue(of({ filename: 'saved.png' })),
      saveProfile: jasmine.createSpy('saveProfile').and.returnValue(of(undefined)),
    } as unknown as AppProfileService;

    const integration: Partial<IntegrationService> = {
      getAppIcon: async () => {
        throw new Error('not found');
      },
    };

    const ngZone = {
      runOutsideAngular: <T>(fn: (...args: any[]) => T): T => {
        outsideAngularCalls++;
        return fn();
      },
      run: <T>(fn: (...args: any[]) => T): T => fn(),
    } as unknown as NgZone;

    const injector = createEnvironmentInjector(
      [
        { provide: AppProfileService, useValue: profileService },
        { provide: INTEGRATION_SERVICE, useValue: integration },
        { provide: NgZone, useValue: ngZone },
      ],
      null as any
    );

    const resolver = runInInjectionContext(injector, () => new DefaultIconResolver());

    // Queue 10 distinct profiles plus 1 erroring profile.
    resolver.resolveIcon(makeProfile({ ID: 'error-app', Icons: [] }));
    for (let i = 0; i < 10; i++) {
      resolver.resolveIcon(makeProfile({ ID: `app-${i}`, Icons: [] }));
    }

    // Drain queued microtasks/deferreds iteratively.
    let guard = 0;
    while (deferreds.length > 0 && guard < 100) {
      guard++;
      const next = deferreds.shift();
      if (next) {
        next();
      }
      await Promise.resolve();
      await Promise.resolve();
      await Promise.resolve();
    }

    expect(outsideAngularCalls).toBeGreaterThan(0);
    expect(maxInFlight).toBeLessThanOrEqual(3);

    // Negative cache: calling resolveIcon again for already-failed app-0 must not re-query.
    const callsBeforeRetry = getProcessesCalls;
    resolver.resolveIcon(makeProfile({ ID: 'app-0', Icons: [] }));
    await Promise.resolve();
    expect(getProcessesCalls).toBe(callsBeforeRetry);
  });
});
