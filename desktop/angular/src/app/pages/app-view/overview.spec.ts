import { ChangeDetectionStrategy, ChangeDetectorRef, NgZone } from '@angular/core';
import { Router } from '@angular/router';
import {
  AppProfile,
  AppProfileService,
  ExpertiseLevel,
  Netquery,
  PortapiService,
} from '@safing/portmaster-api';
import { SfngDialogService } from '@safing/ui';
import { BehaviorSubject, Observable, Subject, of } from 'rxjs';
import { ActionIndicatorService } from 'src/app/shared/action-indicator';
import { ExpertiseService } from 'src/app/shared/expertise';
import { FuzzySearchService } from 'src/app/shared/fuzzySearch';
import { AppOverviewComponent } from './overview';

function makeProfile(idx: number, overrides: Partial<AppProfile> = {}): AppProfile {
  return {
    ID: `app-${idx}`,
    Source: 'local',
    Name: `App ${String(idx).padStart(4, '0')}`,
    LinkedPath: `/usr/bin/app-${idx}`,
    PresentationPath: `/usr/bin/app-${idx}`,
    Fingerprints: [],
    Created: 1,
    LastEdited: 0,
    Description: '',
    Warning: '',
    WarningLastUpdated: '',
    Homepage: '',
    Icons: [],
    Internal: false,
    SecurityLevel: 0,
    ...overrides,
  };
}

describe('AppProfileService.watchProfiles', () => {
  it('shares a single watchAll subscription across concurrent subscribers', () => {
    let subscribeCount = 0;
    let unsubscribeCount = 0;
    const source = new Subject<AppProfile[]>();

    const portapi = {
      watchAll: () =>
        new Observable<AppProfile[]>((obs) => {
          subscribeCount++;
          const sub = source.subscribe(obs);
          return () => {
            unsubscribeCount++;
            sub.unsubscribe();
          };
        }),
    } as unknown as PortapiService;

    const service = new AppProfileService(portapi, {} as any, 'http://127.0.0.1:817/api');

    const receivedA: AppProfile[][] = [];
    const receivedB: AppProfile[][] = [];

    const subA = service.watchProfiles().subscribe((v) => receivedA.push(v));
    source.next([makeProfile(1)]);
    const subB = service.watchProfiles().subscribe((v) => receivedB.push(v));

    expect(subscribeCount).toBe(1);
    expect(receivedA.length).toBe(1);
    expect(receivedB.length).toBe(1);

    subA.unsubscribe();
    expect(unsubscribeCount).toBe(0);
    subB.unsubscribe();
    expect(unsubscribeCount).toBe(1);
  });
});

describe('PortapiService.watchAll', () => {
  it('emits fresh array snapshots on updates and handles new, upd, del cleanly', () => {
    const replies$ = new Subject<any>();
    const fakePortapi = Object.create(PortapiService.prototype) as PortapiService;
    (fakePortapi as any).request = () => replies$.asObservable();

    const snapshots: AppProfile[][] = [];
    const sub = fakePortapi.watchAll<AppProfile>('core:profiles/').subscribe((v) => {
      snapshots.push(v);
    });

    replies$.next({ type: 'ok', key: 'core:profiles/local/a', data: makeProfile(1, { ID: 'a' }) });
    replies$.next({ type: 'ok', key: 'core:profiles/local/b', data: makeProfile(2, { ID: 'b' }) });
    expect(snapshots.length).toBe(0);

    replies$.next({ type: 'done' });
    expect(snapshots.length).toBe(1);
    expect(snapshots[0].map((p) => p.ID)).toEqual(['a', 'b']);

    replies$.next({
      type: 'upd',
      key: 'core:profiles/local/a',
      data: makeProfile(1, { ID: 'a', Name: 'Updated A' }),
    });
    expect(snapshots.length).toBe(2);
    expect(snapshots[1]).not.toBe(snapshots[0]);
    expect(snapshots[1].find((p) => p.ID === 'a')?.Name).toBe('Updated A');

    replies$.next({ type: 'del', key: 'core:profiles/local/b' });
    expect(snapshots.length).toBe(3);
    expect(snapshots[2].map((p) => p.ID)).toEqual(['a']);

    sub.unsubscribe();
  });
});

describe('AppOverviewComponent', () => {
  function setup(profiles$: Observable<AppProfile[]>, activeIds$ = of<string[]>([])) {
    const level$ = new BehaviorSubject<ExpertiseLevel>(ExpertiseLevel.User);
    const expertiseService = {
      get currentLevel() {
        return level$.value;
      },
      change: level$.asObservable(),
    } as unknown as ExpertiseService;

    const profileService = {
      watchProfiles: () => profiles$,
      deleteProfile: () => of(undefined),
    } as unknown as AppProfileService;

    let markCalls = 0;
    const cdr = {
      markForCheck: () => {
        markCalls++;
      },
      detectChanges: () => {
        // noop
      },
    } as unknown as ChangeDetectorRef;

    const searchService = new FuzzySearchService();
    const netquery = {
      getActiveProfileIDs: () => activeIds$,
    } as unknown as Netquery;
    const dialog = {} as SfngDialogService;
    const actionIndicator = {} as ActionIndicatorService;
    const router = { navigate: () => Promise.resolve(true) } as unknown as Router;
    const ngZone = {
      runOutsideAngular: <T>(fn: () => T) => fn(),
      run: <T>(fn: () => T) => fn(),
    } as unknown as NgZone;

    const comp = new AppOverviewComponent(
      profileService,
      cdr,
      searchService,
      netquery,
      dialog,
      actionIndicator,
      router,
      expertiseService,
      ngZone
    );

    return { comp, level$, getMarkCalls: () => markCalls };
  }

  it('uses ChangeDetectionStrategy.OnPush', () => {
    // Check @Component metadata decorator attached by Angular/TS
    const annotations = (AppOverviewComponent as any).__annotations__ || [];
    const cmpMeta = annotations.find((a: any) => a && typeof a === 'object' && 'selector' in a);
    // Fallback for ngc-compiled ɵcmp
    const strategy = cmpMeta?.changeDetection ?? (AppOverviewComponent as any).ɵcmp?.onPush;
    expect(strategy).toBe(ChangeDetectionStrategy.OnPush);
  });

  it('incrementally renders large profile lists while searching across all profiles', () => {
    const manyProfiles = Array.from({ length: 800 }, (_, i) => makeProfile(i));
    const profiles$ = new BehaviorSubject<AppProfile[]>(manyProfiles);
    const { comp } = setup(profiles$);

    comp.ngOnInit();

    expect(comp.total).toBe(800);
    expect(comp.profiles.length).toBe(800);
    expect((comp as any).visibleProfiles.length).toBeLessThan(800);
    expect((comp as any).visibleProfiles.length).toBeGreaterThan(0);

    const initialVisible = (comp as any).visibleProfiles.length;
    (comp as any).loadMore();
    expect((comp as any).visibleProfiles.length).toBeGreaterThan(initialVisible);

    comp.ngOnDestroy();
  });

  it('filters internal profiles by expertise level and tracks isExpert', () => {
    const profiles$ = new BehaviorSubject<AppProfile[]>([
      makeProfile(1, { Internal: false }),
      makeProfile(2, { Internal: true }),
    ]);
    const { comp, level$ } = setup(profiles$);

    comp.ngOnInit();
    expect(comp.profiles.length).toBe(1);
    expect((comp as any).isExpert).toBe(false);

    level$.next(ExpertiseLevel.Expert);
    expect(comp.profiles.length).toBe(1);
    expect((comp as any).isExpert).toBe(true);

    level$.next(ExpertiseLevel.Developer);
    expect(comp.profiles.length).toBe(2);
    expect((comp as any).isExpert).toBe(true);

    comp.ngOnDestroy();
  });

  it('keeps the highlight flag synchronized with displayed profiles while typing and clearing search', () => {
    const profile = makeProfile(1, { Name: 'Firefox', PresentationPath: '/usr/bin/firefox' });
    const { comp, level$ } = setup(of([profile]));
    const clock = jasmine.clock();
    clock.install();
    clock.mockDate();

    try {
      comp.ngOnInit();
      comp.searchApps('firefox');

      expect(comp.searchTerm).toBe('firefox');
      expect(comp.hasSearchHighlight).toBeFalse();
      expect(comp.visibleProfiles[0].Name).toBe('Firefox');

      clock.tick(100);
      expect(comp.hasSearchHighlight).toBeTrue();
      expect(comp.visibleProfiles[0].Name).toBe('<em class="search-result">Firefox</em>');
      expect(comp.visibleProfiles[0].PresentationPath).toBe('/usr/bin/<em class="search-result">firefox</em>');
      expect(profile.Name).toBe('Firefox');

      comp.searchApps('');
      level$.next(ExpertiseLevel.Expert);
      expect(comp.searchTerm).toBe('');
      expect(comp.hasSearchHighlight).toBeTrue();
      expect(comp.visibleProfiles[0].Name).toContain('<em ');

      clock.tick(100);
      expect(comp.hasSearchHighlight).toBeFalse();
      expect(comp.visibleProfiles[0].Name).toBe('Firefox');
      expect(comp.visibleProfiles[0].PresentationPath).toBe('/usr/bin/firefox');
    } finally {
      comp.ngOnDestroy();
      clock.uninstall();
    }
  });

  it('coalesces rapid bursts of profile updates instead of reprocessing every synchronous emission', async () => {
    const profiles$ = new Subject<AppProfile[]>();
    const searchSpy = spyOn(FuzzySearchService.prototype, 'searchList').and.callThrough();
    const { comp } = setup(profiles$);

    comp.ngOnInit();
    const batch = Array.from({ length: 50 }, (_, i) => makeProfile(i));
    for (let i = 0; i < 20; i++) {
      profiles$.next(batch);
    }

    // Leading emission runs immediately; intermediate burst items are coalesced.
    expect(searchSpy.calls.count()).toBeLessThan(5);

    await new Promise((r) => setTimeout(r, 150));
    expect(searchSpy.calls.count()).toBeLessThanOrEqual(3);

    comp.ngOnDestroy();
  });
});
