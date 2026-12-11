import {
  ChangeDetectorRef,
  ElementRef,
  NgZone,
  createEnvironmentInjector,
  runInInjectionContext,
} from '@angular/core';
import { DomSanitizer } from '@angular/platform-browser';
import { AppProfile, AppProfileService, PortapiService } from '@safing/portmaster-api';
import { Subject, map, of, throwError } from 'rxjs';
import { INTEGRATION_SERVICE, IntegrationService } from 'src/app/integration';
import { AppIconComponent } from './app-icon';
import { AppIconResolver, DefaultIconResolver, FailedProfileIcon, ResolvedProfileIcon } from './app-icon-resolver';

const failureTtlMs = 5 * 60 * 1000;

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
      iconResolved$: new Subject<ResolvedProfileIcon>(),
      iconFailed$: new Subject<FailedProfileIcon>(),
      observeVisibility: jasmine.createSpy('observeVisibility').and.returnValue(() => {
        // noop
      }),
      scheduleRetry: jasmine.createSpy('scheduleRetry').and.callFake((delayMs: number, onRetry: () => void) => {
        const timer = setTimeout(onRetry, delayMs);
        return () => clearTimeout(timer);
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
    comp.liveProfile = true;
    comp.profile = makeProfile();
    comp.ngOnInit();

    expect(rafCalls).toBe(0);
    comp.ngOnDestroy();
  });

  it('uses Icons directly from a live full AppProfile without calling watchAppProfile', () => {
    const { comp, watchAppProfile } = createIconComponent();
    comp.liveProfile = true;
    comp.profile = makeProfile({
      ID: 'app-direct',
      Icons: [{ Type: 'api', Source: 'ui', Value: 'abc123.png' }],
    });
    comp.ngOnInit();

    expect(watchAppProfile).not.toHaveBeenCalled();
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/abc123.png');
    comp.ngOnDestroy();
  });

  it('watches a full AppProfile snapshot by default and displays saved icon updates', () => {
    const profiles$ = new Subject<AppProfile>();
    const watchAppProfile = jasmine.createSpy('watchAppProfile').and.returnValue(profiles$);
    const { comp } = createIconComponent({ watchAppProfile });
    const snapshot = makeProfile();

    comp.profile = snapshot;
    comp.ngOnInit();

    expect(watchAppProfile).toHaveBeenCalledOnceWith('local', 'app-1');
    profiles$.next(snapshot);
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/deadbeef.png');

    profiles$.next(makeProfile({
      Icons: [{ Type: 'api', Source: 'ui', Value: 'saved.png' }],
    }));
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/saved.png');
    comp.ngOnDestroy();
  });

  it('switches icon sources when liveProfile changes after init', () => {
    const { comp, watchAppProfile } = createIconComponent();
    comp.profile = makeProfile({
      Icons: [{ Type: 'api', Source: 'ui', Value: 'direct.png' }],
    });
    comp.ngOnInit();
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/deadbeef.png');

    comp.liveProfile = '';
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/direct.png');

    comp.liveProfile = 'false';
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/deadbeef.png');
    comp.liveProfile = false;
    expect(watchAppProfile).toHaveBeenCalledTimes(2);
    comp.ngOnDestroy();
  });

  it('updates icon when the same profile ID receives updated Icons', () => {
    const { comp } = createIconComponent();
    comp.liveProfile = true;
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

    comp.liveProfile = true;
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

    comp.liveProfile = true;
    comp.profile = makeProfile({
      ID: 'lazy-app',
      Name: '<em class="search-result">Firefox</em>',
      PresentationPath: '/usr/bin/<em class="search-result">firefox</em>',
      Icons: [],
    });
    comp.ngOnInit();

    expect(watchAppProfile).not.toHaveBeenCalled();
    expect(observeVisibility).toHaveBeenCalled();
    expect(resolveIcon).not.toHaveBeenCalled();

    // Simulate scrolling into view
    expect(triggerVisible).not.toBeNull();
    if (triggerVisible) {
      (triggerVisible as () => void)();
    }
    expect(resolveIcon).toHaveBeenCalledOnceWith({ Source: 'local', ID: 'lazy-app' });

    // Simulate resolver finishing and emitting the new icon filename
    iconResolved$.next({ key: 'local/lazy-app', filename: 'resolved.png' });
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/resolved.png');

    comp.ngOnDestroy();
  });

  it('requests resolution by identity for watched profiles without icons', () => {
    const observeVisibility = jasmine.createSpy('observeVisibility').and.callFake(
      (_el: Element, onVisible: () => void) => {
        onVisible();
        return () => {
          // noop
        };
      }
    );
    const watchAppProfile = jasmine.createSpy('watchAppProfile').and.returnValue(of(makeProfile({ Icons: [] })));
    const { comp, resolver } = createIconComponent({ watchAppProfile, resolver: { observeVisibility } });

    comp.profile = 'local/app-1';
    comp.ngOnInit();

    expect(resolver.resolveIcon).toHaveBeenCalledOnceWith({ Source: 'local', ID: 'app-1' });
    comp.ngOnDestroy();
  });

  it('cancels pending visibility work when a watched profile gains an icon', () => {
    const profiles$ = new Subject<AppProfile>();
    const watchAppProfile = jasmine.createSpy('watchAppProfile').and.returnValue(profiles$);
    const unobserve = jasmine.createSpy('unobserve');
    const observeVisibility = jasmine.createSpy('observeVisibility').and.returnValue(unobserve);
    const { comp, resolver } = createIconComponent({ watchAppProfile, resolver: { observeVisibility } });

    comp.profile = 'local/app-1';
    comp.ngOnInit();
    profiles$.next(makeProfile({ Icons: [] }));
    expect(observeVisibility).toHaveBeenCalledTimes(1);
    expect(unobserve).not.toHaveBeenCalled();

    profiles$.next(makeProfile());
    expect(unobserve).toHaveBeenCalledTimes(1);
    expect(observeVisibility).toHaveBeenCalledTimes(1);
    expect(resolver.resolveIcon).not.toHaveBeenCalled();
    expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/deadbeef.png');

    comp.ngOnDestroy();
    expect(unobserve).toHaveBeenCalledTimes(1);
  });

  describe('automatic retries', () => {
    const failure = { key: 'local/app-1', retryAfterMs: failureTtlMs };
    let iconFailed$: Subject<FailedProfileIcon>;
    let iconResolved$: Subject<ResolvedProfileIcon>;
    let observeVisibility: jasmine.Spy;
    let visible: boolean;
    let pendingVisibility: (() => void) | undefined;

    beforeEach(() => {
      jasmine.clock().install();
      iconFailed$ = new Subject<FailedProfileIcon>();
      iconResolved$ = new Subject<ResolvedProfileIcon>();
      visible = true;
      pendingVisibility = undefined;
      observeVisibility = jasmine.createSpy('observeVisibility').and.callFake(
        (_element: Element, onVisible: () => void) => {
          if (visible) {
            onVisible();
          } else {
            pendingVisibility = () => {
              pendingVisibility = undefined;
              onVisible();
            };
          }
          return () => {
            pendingVisibility = undefined;
          };
        }
      );
    });

    afterEach(() => {
      jasmine.clock().uninstall();
    });

    function createRetryComponent(watchAppProfile?: jasmine.Spy) {
      return createIconComponent({
        watchAppProfile,
        resolver: { iconFailed$, iconResolved$, observeVisibility },
      });
    }

    it('retries a visible live profile at failure expiry with the same profile signature', () => {
      const { comp, resolver } = createRetryComponent();
      const profile = makeProfile({ Icons: [] });
      comp.liveProfile = true;
      comp.profile = profile;
      comp.ngOnInit();
      expect(resolver.resolveIcon).toHaveBeenCalledTimes(1);

      iconFailed$.next({ ...failure, key: 'local/other' });
      expect(resolver.scheduleRetry).not.toHaveBeenCalled();
      iconFailed$.next(failure);
      jasmine.clock().tick(failureTtlMs - 1);
      comp.profile = { ...profile };
      expect(observeVisibility).toHaveBeenCalledTimes(1);

      iconFailed$.next({ ...failure, retryAfterMs: 1 });
      jasmine.clock().tick(1);
      expect(observeVisibility).toHaveBeenCalledTimes(2);
      expect(resolver.resolveIcon).toHaveBeenCalledTimes(2);

      iconFailed$.next(failure);
      iconResolved$.next({ key: failure.key, filename: 'resolved.png' });
      iconFailed$.next(failure);
      jasmine.clock().tick(failureTtlMs);
      expect(resolver.scheduleRetry).toHaveBeenCalledTimes(3);
      expect(observeVisibility).toHaveBeenCalledTimes(2);
      expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/resolved.png');
      comp.ngOnDestroy();
    });

    it('re-arms a watched profile at expiry and cancels retries when the watch supplies an icon', () => {
      const profiles$ = new Subject<AppProfile>();
      const watchAppProfile = jasmine.createSpy('watchAppProfile').and.returnValue(profiles$);
      const { comp, resolver } = createRetryComponent(watchAppProfile);
      comp.profile = 'local/app-1';
      comp.ngOnInit();
      profiles$.next(makeProfile({ Icons: [] }));
      expect(resolver.resolveIcon).toHaveBeenCalledTimes(1);

      visible = false;
      iconFailed$.next(failure);
      jasmine.clock().tick(failureTtlMs);
      expect(observeVisibility).toHaveBeenCalledTimes(2);
      expect(resolver.resolveIcon).toHaveBeenCalledTimes(1);

      visible = true;
      pendingVisibility?.();
      expect(resolver.resolveIcon).toHaveBeenCalledTimes(2);

      iconFailed$.next(failure);
      jasmine.clock().tick(failureTtlMs);
      expect(resolver.resolveIcon).toHaveBeenCalledTimes(3);

      iconFailed$.next(failure);
      profiles$.next(makeProfile());
      iconFailed$.next(failure);
      jasmine.clock().tick(failureTtlMs);
      expect(resolver.scheduleRetry).toHaveBeenCalledTimes(3);
      expect(observeVisibility).toHaveBeenCalledTimes(3);
      expect(comp.src).toBe('http://127.0.0.1:817/api/v1/profile/icon/deadbeef.png');
      comp.ngOnDestroy();
    });

    it('cancels a scheduled retry on destroy', () => {
      const { comp, resolver } = createRetryComponent();
      comp.liveProfile = true;
      comp.profile = makeProfile({ Icons: [] });
      comp.ngOnInit();

      iconFailed$.next(failure);
      expect(resolver.scheduleRetry).toHaveBeenCalledOnceWith(failureTtlMs, jasmine.any(Function));
      comp.ngOnDestroy();
      iconFailed$.next(failure);
      jasmine.clock().tick(failureTtlMs);

      expect(resolver.scheduleRetry).toHaveBeenCalledTimes(1);
      expect(observeVisibility).toHaveBeenCalledTimes(1);
      expect(resolver.resolveIcon).toHaveBeenCalledTimes(1);
    });
  });
});

describe('DefaultIconResolver', () => {
  const iconData = 'data:image/png;base64,aWNvbg==';

  function setupResolver() {
    const getAppProfile = jasmine.createSpy('getAppProfile').and.returnValue(of(makeProfile({ Icons: [] })));
    const getProcessesByProfile = jasmine.createSpy('getProcessesByProfile').and.returnValue(of([]));
    const setProfileIcon = jasmine.createSpy('setProfileIcon').and.returnValue(of({ filename: 'saved.png' }));
    const saveProfile = jasmine.createSpy('saveProfile').and.returnValue(of(undefined));
    const profileService = { getAppProfile, getProcessesByProfile, setProfileIcon, saveProfile };

    const getAppIcon = jasmine.createSpy('getAppIcon').and.resolveTo(iconData);
    const integration: Partial<IntegrationService> = {
      getAppIcon,
    };

    const runOutsideAngular = jasmine.createSpy('runOutsideAngular').and.callFake((fn: () => void) => fn());
    const ngZone = {
      runOutsideAngular,
      run: <T>(fn: () => T): T => fn(),
    };

    const injector = createEnvironmentInjector(
      [
        { provide: AppProfileService, useValue: profileService },
        { provide: INTEGRATION_SERVICE, useValue: integration },
        { provide: NgZone, useValue: ngZone },
      ],
      null as any
    );

    const resolver = runInInjectionContext(injector, () => new DefaultIconResolver());
    const resolved: ResolvedProfileIcon[] = [];
    const failed: FailedProfileIcon[] = [];
    resolver.iconResolved$.subscribe((icon) => resolved.push(icon));
    resolver.iconFailed$.subscribe((failure) => failed.push(failure));
    return { resolver, ...profileService, getAppIcon, runOutsideAngular, resolved, failed };
  }

  function flushResolution(): Promise<void> {
    return new Promise((resolve) => setTimeout(resolve, 0));
  }

  it('limits concurrency to three, deduplicates requests and retries failures after five minutes', async () => {
    const { resolver, getAppProfile, getProcessesByProfile, getAppIcon, runOutsideAngular, failed } = setupResolver();
    const pending$ = new Subject<void>();
    getAppProfile.and.callFake((_source: string, id: string) => {
      const profile = makeProfile({ ID: id, Icons: [] });
      return id === 'app-3' ? of(profile) : pending$.pipe(map(() => profile));
    });
    getProcessesByProfile.and.returnValue(throwError(() => new Error('HTTP 500')));
    getAppIcon.and.rejectWith(new Error('not found'));
    let now = 1000;
    spyOn(Date, 'now').and.callFake(() => now);

    for (const id of ['app-0', 'app-1', 'app-2', 'app-3', 'app-0', 'app-3']) {
      resolver.resolveIcon({ Source: 'local', ID: id });
    }

    expect(getAppProfile.calls.allArgs()).toEqual([
      ['local', 'app-0'], ['local', 'app-1'], ['local', 'app-2'],
    ]);
    expect(runOutsideAngular).toHaveBeenCalledTimes(4);

    pending$.next();
    pending$.complete();
    await flushResolution();
    expect(getAppProfile).toHaveBeenCalledTimes(4);
    expect(getAppIcon).toHaveBeenCalledTimes(4);
    expect(failed.filter(({ key }) => key === 'local/app-3')).toEqual([
      { key: 'local/app-3', retryAfterMs: failureTtlMs },
    ]);

    now += failureTtlMs - 1;
    resolver.resolveIcon({ Source: 'local', ID: 'app-3' });
    expect(getAppProfile).toHaveBeenCalledTimes(4);
    expect(failed[failed.length - 1]).toEqual({ key: 'local/app-3', retryAfterMs: 1 });

    now++;
    resolver.resolveIcon({ Source: 'local', ID: 'app-3' });
    await flushResolution();
    expect(getAppProfile).toHaveBeenCalledTimes(5);
    expect(getAppIcon).toHaveBeenCalledTimes(5);
  });

  it('schedules retries outside Angular and returns a timeout cleanup', () => {
    const { resolver, runOutsideAngular } = setupResolver();
    const onRetry = jasmine.createSpy('onRetry');
    const clock = jasmine.clock();
    clock.install();
    try {
      const cancel = resolver.scheduleRetry(100, onRetry);
      expect(runOutsideAngular).toHaveBeenCalledTimes(1);
      clock.tick(99);
      expect(onRetry).not.toHaveBeenCalled();
      cancel();
      clock.tick(1);
      expect(onRetry).not.toHaveBeenCalled();

      resolver.scheduleRetry(100, onRetry);
      clock.tick(100);
      expect(onRetry).toHaveBeenCalledTimes(1);
    } finally {
      clock.uninstall();
    }
  });

  it('uses canonical paths for queued work and saves a clone of the latest profile after upload', async () => {
    const { resolver, getAppProfile, getProcessesByProfile, getAppIcon, setProfileIcon, saveProfile, resolved } = setupResolver();
    const blockers$ = new Subject<AppProfile>();
    const upload$ = new Subject<{ filename: string }>();
    const displayProfile = makeProfile({
      ID: 'queued',
      Name: '<em class="search-result">Firefox</em>',
      PresentationPath: '/usr/bin/<em class="search-result">firefox</em>',
      Config: { core: { enabled: false } },
      Icons: [],
    });
    const queuedEdit = makeProfile({
      ID: 'queued',
      LinkedPath: '/opt/firefox/bin/firefox',
      PresentationPath: '/opt/firefox',
      Config: { core: { enabled: true } },
      Icons: [],
    });
    const latestEdit = { ...queuedEdit, Name: 'Firefox Work', Config: { core: { enabled: false, mode: 'custom' } } };
    let canonical = makeProfile({ ID: 'queued', Config: { core: { enabled: false } }, Icons: [] });
    getAppProfile.and.callFake((_source: string, id: string) => id === 'queued' ? of(canonical) : blockers$);
    setProfileIcon.and.returnValue(upload$);

    for (const id of ['blocker-1', 'blocker-2', 'blocker-3']) {
      resolver.resolveIcon({ Source: 'local', ID: id });
    }
    resolver.resolveIcon(displayProfile);
    expect(getAppProfile).not.toHaveBeenCalledWith('local', 'queued');
    canonical = queuedEdit;
    blockers$.next(makeProfile({ Icons: [{ Type: 'path', Source: 'user', Value: '/icon.png' }] }));
    blockers$.complete();
    await flushResolution();

    expect(getProcessesByProfile).toHaveBeenCalledOnceWith(queuedEdit);
    expect(getAppIcon).toHaveBeenCalledOnceWith({
      execPath: '/opt/firefox/bin/firefox',
      cmdline: '/opt/firefox',
      matchingPath: '/opt/firefox',
      pid: -1,
    });
    expect(setProfileIcon).toHaveBeenCalledOnceWith(jasmine.any(ArrayBuffer), 'image/png');
    expect(saveProfile).not.toHaveBeenCalled();

    canonical = latestEdit;
    upload$.next({ filename: 'saved.png' });
    upload$.complete();
    await flushResolution();

    expect(getAppProfile.calls.allArgs().filter(([, id]) => id === 'queued')).toEqual([
      ['local', 'queued'], ['local', 'queued'], ['local', 'queued'],
    ]);
    expect(saveProfile).toHaveBeenCalledOnceWith({
      ...latestEdit,
      Icons: [{ Type: 'api', Source: 'ui', Value: 'saved.png' }],
    });
    const saved = saveProfile.calls.mostRecent().args[0] as AppProfile;
    expect(saved).not.toBe(latestEdit);
    expect(saved.Config).not.toBe(latestEdit.Config);
    expect(latestEdit.Icons).toEqual([]);
    expect(resolved).toEqual([{ key: 'local/queued', filename: 'saved.png' }]);
  });

  for (const [type, value, emits] of [
    ['api', 'existing.png', true],
    ['api', '', false],
    ['path', '/icon.png', false],
  ] as const) {
    it(`skips resolution for a canonical ${type} icon with value ${JSON.stringify(value)}`, async () => {
      const { resolver, getAppProfile, getProcessesByProfile, getAppIcon, setProfileIcon, saveProfile, resolved } = setupResolver();
      getAppProfile.and.returnValue(of(makeProfile({ Icons: [{ Type: type, Source: 'user', Value: value }] })));

      resolver.resolveIcon({ Source: 'local', ID: 'app-1' });
      await flushResolution();

      expect(getProcessesByProfile).not.toHaveBeenCalled();
      expect(getAppIcon).not.toHaveBeenCalled();
      expect(setProfileIcon).not.toHaveBeenCalled();
      expect(saveProfile).not.toHaveBeenCalled();
      expect(resolved).toEqual(emits ? [{ key: 'local/app-1', filename: value }] : []);
    });
  }

  for (const stage of ['lookup', 'upload'] as const) {
    it(`preserves a user icon added during ${stage}`, async () => {
      const { resolver, getAppProfile, getAppIcon, setProfileIcon, saveProfile, resolved } = setupResolver();
      const iconless = of(makeProfile({ Icons: [] }));
      const withIcon = of(makeProfile({ Icons: [{ Type: 'api', Source: 'user', Value: 'user.png' }] }));
      getAppProfile.and.returnValues(...(stage === 'lookup' ? [iconless, withIcon] : [iconless, iconless, withIcon]));

      resolver.resolveIcon({ Source: 'local', ID: 'app-1' });
      await flushResolution();

      expect(getAppIcon).toHaveBeenCalledTimes(1);
      expect(setProfileIcon).toHaveBeenCalledTimes(stage === 'lookup' ? 0 : 1);
      expect(saveProfile).not.toHaveBeenCalled();
      expect(resolved).toEqual([{ key: 'local/app-1', filename: 'user.png' }]);
    });
  }

  for (const [stage, failedRead] of [['initial lookup', 1], ['before upload', 2], ['before save', 3]] as const) {
    it(`handles a failed profile read ${stage}`, async () => {
      const { resolver, getAppProfile, setProfileIcon, saveProfile, resolved, failed } = setupResolver();
      let reads = 0;
      getAppProfile.and.callFake(() => ++reads === failedRead
        ? throwError(() => new Error('profile unavailable'))
        : of(makeProfile({ Icons: [] })));

      resolver.resolveIcon({ Source: 'local', ID: 'app-1' });
      await flushResolution();

      expect(getAppProfile).toHaveBeenCalledTimes(failedRead);
      expect(setProfileIcon).toHaveBeenCalledTimes(failedRead === 3 ? 1 : 0);
      expect(saveProfile).not.toHaveBeenCalled();
      expect(resolved).toEqual([]);
      expect(failed).toEqual([{ key: 'local/app-1', retryAfterMs: failureTtlMs }]);
    });
  }
});
