import {
  ChangeDetectionStrategy,
  ChangeDetectorRef,
  Component,
  ElementRef,
  NgZone,
  OnDestroy,
  OnInit,
  TrackByFunction,
  ViewChild,
} from '@angular/core';
import {
  AppProfile,
  AppProfileService,
  ExpertiseLevelNumber,
  Netquery,
  trackById,
} from '@safing/portmaster-api';
import { SfngDialogService } from '@safing/ui';
import {
  BehaviorSubject,
  Subscription,
  asyncScheduler,
  combineLatest,
  forkJoin,
  of,
} from 'rxjs';
import {
  catchError,
  debounceTime,
  distinctUntilChanged,
  filter,
  startWith,
  throttleTime,
} from 'rxjs/operators';
import { FuzzySearchService } from 'src/app/shared/fuzzySearch';
import { ExpertiseService } from 'src/app/shared/expertise';
import { EditProfileDialog } from './../../shared/edit-profile-dialog/edit-profile-dialog';
import { coerceBooleanProperty } from '@angular/cdk/coercion';
import { MergeProfileDialogComponent } from './merge-profile-dialog/merge-profile-dialog.component';
import { ActionIndicatorService } from 'src/app/shared/action-indicator';
import { Router } from '@angular/router';
import {
  ImportConfig,
  ImportDialogComponent,
} from 'src/app/shared/config/import-dialog/import-dialog.component';

interface LocalAppProfile extends AppProfile {
  hasConfigChanges: boolean;
  selected: boolean;
}

@Component({
  selector: 'app-settings-overview',
  templateUrl: './overview.html',
  styleUrls: ['../page.scss', './overview.scss'],
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class AppOverviewComponent implements OnInit, OnDestroy {
  private subscription = Subscription.EMPTY;
  private loadMoreObserver: IntersectionObserver | null = null;
  private sentinelEl: Element | null = null;
  private appliedSearchTerm = '';

  /** Number of profiles appended per scroll chunk in the "All" section */
  readonly pageSize = 120;
  private displayLimit = this.pageSize;

  /** Whether or not we are currently loading */
  loading = true;

  /** Whether expert-level metadata (presentation paths) is shown */
  isExpert = false;

  /** All application profiles that are actually running */
  runningProfiles: LocalAppProfile[] = [];

  /** All application profiles that have been edited recently */
  recentlyEdited: LocalAppProfile[] = [];

  /** All application profiles (filtered & sorted) */
  profiles: LocalAppProfile[] = [];

  /** Currently rendered slice of `profiles` in the "All" section */
  visibleProfiles: LocalAppProfile[] = [];

  /** The current search term */
  searchTerm = '';

  /** total number of profiles */
  total = 0;

  get hasMoreProfiles(): boolean {
    return this.visibleProfiles.length < this.profiles.length;
  }

  get hasSearchHighlight(): boolean {
    return this.appliedSearchTerm.length >= 3;
  }

  @ViewChild('loadMoreSentinel')
  set loadMoreSentinel(ref: ElementRef<HTMLElement> | undefined) {
    const el = ref?.nativeElement ?? null;
    if (el === this.sentinelEl) {
      return;
    }
    if (this.sentinelEl && this.loadMoreObserver) {
      this.loadMoreObserver.unobserve(this.sentinelEl);
    }
    this.sentinelEl = el;
    if (el && typeof IntersectionObserver !== 'undefined') {
      if (!this.loadMoreObserver) {
        this.ngZone.runOutsideAngular(() => {
          this.loadMoreObserver = new IntersectionObserver(
            (entries) => {
              if (entries.some((e) => e.isIntersecting) && this.hasMoreProfiles) {
                this.ngZone.run(() => this.loadMore());
              }
            },
            { rootMargin: '400px' }
          );
        });
      }
      this.loadMoreObserver?.observe(el);
    }
  }

  /** Whether or not we are in profile-selection mode */
  set selectMode(v: any) {
    this._selectMode = coerceBooleanProperty(v);

    // reset all previous profile selections
    if (!this._selectMode) {
      this.profiles.forEach((profile) => (profile.selected = false));
    }
    this.changeDetector.markForCheck();
  }
  get selectMode() {
    return this._selectMode;
  }
  private _selectMode = false;

  get selectedProfileCount() {
    return this.profiles.reduce(
      (sum, profile) => (profile.selected ? sum + 1 : sum),
      0
    );
  }

  /** Observable emitting the search term */
  private onSearch = new BehaviorSubject('');

  /** TrackBy function for the profiles. */
  trackProfile: TrackByFunction<LocalAppProfile> = trackById;

  constructor(
    private profileService: AppProfileService,
    private changeDetector: ChangeDetectorRef,
    private searchService: FuzzySearchService,
    private netquery: Netquery,
    private dialog: SfngDialogService,
    private actionIndicator: ActionIndicatorService,
    private router: Router,
    private expertiseService: ExpertiseService,
    private ngZone: NgZone
  ) { }

  loadMore() {
    if (!this.hasMoreProfiles) {
      return;
    }
    this.displayLimit = Math.min(
      this.profiles.length,
      this.displayLimit + this.pageSize
    );
    this.visibleProfiles = this.profiles.slice(0, this.displayLimit);
    this.changeDetector.markForCheck();

    // Re-arm IntersectionObserver so very tall viewports continue filling
    // if the sentinel remains within rootMargin after appending a chunk.
    if (this.hasMoreProfiles && this.sentinelEl && this.loadMoreObserver) {
      const el = this.sentinelEl;
      const observer = this.loadMoreObserver;
      this.ngZone.runOutsideAngular(() => {
        observer.unobserve(el);
        Promise.resolve().then(() => {
          if (this.sentinelEl === el && this.loadMoreObserver === observer && this.hasMoreProfiles) {
            observer.observe(el);
          }
        });
      });
    }
  }

  handleProfileClick(profile: LocalAppProfile, event: MouseEvent) {
    if (event.shiftKey) {
      // stay on the same page as clicking the app actually triggers
      // a navigation before this handler is executed.
      this.router.navigate(['/app/overview']);

      this.selectMode = true;

      event.preventDefault();
      event.stopImmediatePropagation();
      event.stopPropagation();
    }

    if (this.selectMode) {
      profile.selected = !profile.selected;
      this.changeDetector.markForCheck();
    }

    if (event.shiftKey && this.selectedProfileCount === 0) {
      this.selectMode = false;
    }
  }

  importProfile() {
    const importConfig: ImportConfig = {
      type: 'profile',
      key: '',
    };

    this.dialog.create(ImportDialogComponent, {
      data: importConfig,
      autoclose: false,
      backdrop: 'light',
    });
  }

  stripHtmlTags(text: string): string {
    if (!text) return '';
    // Only strip if we have proper HTML tags (opening and closing with same tag name)
    return text.replace(/<([a-zA-Z][a-zA-Z0-9]*)[^>]*>([^<]*)<\/\1>/g, '$2');
  }

  openMergeDialog() {
    this.dialog.create(MergeProfileDialogComponent, {
      autoclose: true,
      backdrop: 'light',
      data: this.profiles
        .filter((p) => p.selected)
        .map((p) => ({
          ...p,
          // Strip HTML tags from Name if it exists (e.g., highlighted search results)
          ...(p.Name ? { Name: this.stripHtmlTags(p.Name) } : {}),
        })),
    });

    this.selectMode = false;
  }

  deleteSelectedProfiles() {
    this.dialog
      .confirm({
        header: 'Confirm Profile Deletion',
        message: `Are you sure you want to delete all ${this.selectedProfileCount} selected profiles?`,
        caption: 'Attention',
        buttons: [
          {
            id: 'no',
            text: 'Cancel',
            class: 'outline',
          },
          {
            id: 'yes',
            text: 'Delete',
            class: 'danger',
          },
        ],
      })
      .onAction('yes', () => {
        forkJoin(
          this.profiles
            .filter((profile) => profile.selected)
            .map((p) => this.profileService.deleteProfile(p))
        ).subscribe({
          next: () => {
            this.actionIndicator.success(
              'Selected Profiles Delete',
              'All selected profiles have been deleted'
            );
          },
          error: (err) => {
            this.actionIndicator.error(
              'Failed To Delete Profiles',
              `An error occured while deleting some profiles: ${this.actionIndicator.getErrorMessgae(
                err
              )}`
            );
          },
        });
      })
      .onClose.subscribe(() => (this.selectMode = false));
  }

  ngOnInit() {
    // watch all profiles (coalescing rapid update bursts) and re-emit when the
    // user changes the search text, active profiles arrive, or expertise changes.
    this.subscription = combineLatest([
      this.profileService
        .watchProfiles()
        .pipe(throttleTime(100, asyncScheduler, { leading: true, trailing: true })),
      this.onSearch.pipe(debounceTime(100), startWith(''), distinctUntilChanged()),
      this.netquery
        .getActiveProfileIDs()
        .pipe(catchError(() => of([] as string[])), startWith([] as string[])),
      this.expertiseService.change,
    ]).subscribe(([profiles, searchTerm, activeProfiles, expertiseLevel]) => {
      this.loading = false;

      const currentLevel = ExpertiseLevelNumber[expertiseLevel];
      const showInternal = currentLevel >= ExpertiseLevelNumber.developer;
      this.isExpert = currentLevel >= ExpertiseLevelNumber.expert;

      const eligibleProfiles = showInternal
        ? profiles
        : profiles.filter((p) => !p.Internal);

      if (searchTerm !== this.appliedSearchTerm) {
        this.displayLimit = this.pageSize;
      }

      // find all profiles that match the search term. For searchTerm="" this
      // will return all profiles.
      const filtered = this.searchService.searchList(eligibleProfiles, searchTerm, {
        ignoreLocation: true,
        ignoreFieldNorm: true,
        threshold: 0.1,
        minMatchCharLength: 3,
        keys: ['Name', 'PresentationPath'],
      });

      // create a lookup map of all profiles we already loaded so we don't lose
      // selection state when a profile has been updated.
      const oldProfiles = new Map<string, LocalAppProfile>(
        this.profiles.map((profile) => [
          `${profile.Source}/${profile.ID}`,
          profile,
        ])
      );

      const activeSet = new Set(activeProfiles);

      // Prepare new, empty lists for our groups
      const nextProfiles: LocalAppProfile[] = [];
      const nextRunning: LocalAppProfile[] = [];
      const nextRecentlyEdited: LocalAppProfile[] = [];

      // calculate the threshold for "recently-used" (1 week).
      const recentlyUsedThreshold =
        new Date().valueOf() / 1000 - 60 * 60 * 24 * 7;

      // flatten the filtered profiles, sort them by name and group them into
      // our "app-groups" (active, recentlyUsed, others)
      this.total = filtered.length;
      const sorted = filtered
        .map((item) => ({
          profile: item.item,
          sortKey: (item.item.Name || '').toLocaleLowerCase(),
        }))
        .sort((a, b) => {
          if (a.sortKey > b.sortKey) {
            return 1;
          }
          if (a.sortKey < b.sortKey) {
            return -1;
          }
          return 0;
        });

      for (const { profile } of sorted) {
        const scopedId = `${profile.Source}/${profile.ID}`;
        const local: LocalAppProfile = {
          ...profile,
          hasConfigChanges:
            profile.LastEdited > 0 && Object.keys(profile.Config || {}).length > 0,
          selected: oldProfiles.get(scopedId)?.selected || false,
        };

        if (activeSet.has(scopedId)) {
          nextRunning.push(local);
        } else if (profile.LastEdited >= recentlyUsedThreshold) {
          nextRecentlyEdited.push(local);
        }

        // we always add the profile to "All Apps"
        nextProfiles.push(local);
      }

      this.appliedSearchTerm = searchTerm;
      this.profiles = nextProfiles;
      this.runningProfiles = nextRunning;
      this.recentlyEdited = nextRecentlyEdited;
      this.visibleProfiles = nextProfiles.slice(0, this.displayLimit);

      this.changeDetector.markForCheck();
    });
  }

  /**
   * @private
   *
   * Used as an ngModelChange callback on the search-input.
   *
   * @param term The search term entered by the user
   */
  searchApps(term: string) {
    this.searchTerm = term;
    this.onSearch.next(term);
  }

  /**
   * @private
   *
   * Opens the create profile dialog
   */
  createProfile() {
    const ref = this.dialog.create(EditProfileDialog, {
      backdrop: true,
      autoclose: false,
    });

    ref.onClose.pipe(filter((action) => action === 'saved')).subscribe(() => {
      // reset the search and reload to make sure the new
      // profile shows up
      this.searchApps('');
    });
  }

  ngOnDestroy() {
    this.subscription.unsubscribe();
    this.loadMoreObserver?.disconnect();
    this.loadMoreObserver = null;
    this.sentinelEl = null;
  }
}
