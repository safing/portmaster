import {
  ChangeDetectorRef,
  Component,
  OnDestroy,
  OnInit,
  TrackByFunction,
} from '@angular/core';
import {
  AppProfile,
  AppProfileService,
  ExpertiseLevel,
  Netquery,
  trackById,
} from '@safing/portmaster-api';
import { SfngDialogService } from '@safing/ui';
import { BehaviorSubject, Subscription, combineLatest, forkJoin } from 'rxjs';
import { debounceTime, filter, startWith } from 'rxjs/operators';
import {
  fadeInAnimation,
  fadeInListAnimation,
  moveInOutListAnimation,
} from 'src/app/shared/animations';
import { FuzzySearchService } from 'src/app/shared/fuzzySearch';
import { EditProfileDialog } from './../../shared/edit-profile-dialog/edit-profile-dialog';
import { coerceBooleanProperty } from '@angular/cdk/coercion';
import { MergeProfileDialogComponent } from './merge-profile-dialog/merge-profile-dialog.component';
import { ActionIndicatorService } from 'src/app/shared/action-indicator';
import { Router } from '@angular/router';
import {
  ImportConfig,
  ImportDialogComponent,
} from 'src/app/shared/config/import-dialog/import-dialog.component';
import { ExpertiseService } from 'src/app/shared/expertise';

interface LocalAppProfile extends AppProfile {
  hasConfigChanges: boolean;
  selected: boolean;
}

type ProfileSection = 'running' | 'recentlyEdited' | 'all';

interface SelectionAnchor {
  section: ProfileSection;
  key: string;
}

@Component({
  selector: 'app-settings-overview',
  templateUrl: './overview.html',
  styleUrls: ['../page.scss', './overview.scss'],
  animations: [fadeInAnimation, fadeInListAnimation, moveInOutListAnimation],
})
export class AppOverviewComponent implements OnInit, OnDestroy {
  private subscription = Subscription.EMPTY;

  /** Whether or not we are currently loading */
  loading = true;

  /** All application profiles that are actually running */
  runningProfiles: LocalAppProfile[] = [];

  /** All application profiles that have been edited recently */
  recentlyEdited: LocalAppProfile[] = [];

  /** All application profiles */
  profiles: LocalAppProfile[] = [];

  /** The current search term */
  searchTerm: string = '';

  /** total number of profiles */
  total: number = 0;

  appliedSearchTerm = '';

  selectionAnchor: SelectionAnchor | null = null;

  private latestRawProfiles: AppProfile[] = [];

  private activeProfileIDs: string[] = [];

  /** Whether or not we are in profile-selection mode */
  set selectMode(v: any) {
    this._selectMode = coerceBooleanProperty(v);

    if (!this._selectMode) {
      this.deselectAll();
    }
  }
  get selectMode() {
    return this._selectMode;
  }
  private _selectMode = false;

  get selectedProfileCount() {
    return this.profiles.reduce(
      (sum, profile) =>
        profile.selected && this.isProfileShown(profile) ? sum + 1 : sum,
      0
    );
  }

  get isSearchFiltered() {
    return this.appliedSearchTerm.trim().length >= 3;
  }

  get shownProfileCount() {
    return this.getShownProfiles().length;
  }

  get allShownProfilesSelected() {
    const shownProfiles = this.getShownProfiles();
    return (
      shownProfiles.length > 0 &&
      shownProfiles.every((profile) => profile.selected)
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
    private expertiseService: ExpertiseService
  ) { }

  handleProfileClick(
    profile: LocalAppProfile,
    event: Event,
    section: ProfileSection = 'all'
  ) {
    const shiftKey = 'shiftKey' in event && Boolean(event.shiftKey);
    if (!this.selectMode && !shiftKey) {
      this.router.navigate(['/app', profile.Source, profile.ID]);
      return;
    }

    if (shiftKey) {
      event.preventDefault();
      event.stopPropagation();
    }
    this.handleSelectionClick(profile, shiftKey, section);
  }

  handleCheckboxClick(
    profile: LocalAppProfile,
    event: MouseEvent,
    section: ProfileSection = 'all'
  ) {
    event.stopPropagation();
    const selected = this.handleSelectionClick(profile, event.shiftKey, section);

    // A native click toggles the checkbox before the handler runs. A range
    // uses the anchor's state, which may differ from that native toggle.
    const checkbox = event.currentTarget as HTMLInputElement | null;
    if (checkbox) {
      checkbox.checked = selected;
    }
  }

  private handleSelectionClick(
    profile: LocalAppProfile,
    extendSelection: boolean,
    section: ProfileSection
  ): boolean {
    if (!this.selectMode && !extendSelection) {
      return false;
    }

    this.applyPendingSearch();
    const key = this.profileKey(profile);
    const resolved = this.getSectionProfiles(section)
      .find((item) => this.profileKey(item) === key);
    if (!resolved || !this.isProfileShown(resolved)) {
      return false;
    }

    if (extendSelection) {
      this.clearTextSelection();
      if (this.selectMode && this.applyRangeSelection(resolved, section)) {
        return resolved.selected;
      }
    }

    resolved.selected = !this.selectMode || !resolved.selected;
    this.selectMode = true;
    this.selectionAnchor = { section, key };
    return resolved.selected;
  }

  private applyRangeSelection(
    profile: LocalAppProfile,
    section: ProfileSection
  ): boolean {
    const anchor = this.selectionAnchor;
    if (!anchor || anchor.section !== section) {
      return false;
    }

    const sectionProfiles = this.getSectionProfiles(section)
      .filter((item) => this.isProfileShown(item));
    const anchorIndex = sectionProfiles.findIndex(
      (item) => this.profileKey(item) === anchor.key
    );
    const clickedKey = this.profileKey(profile);
    const clickedIndex = sectionProfiles.findIndex(
      (item) => this.profileKey(item) === clickedKey
    );

    if (anchorIndex < 0 || clickedIndex < 0) {
      return false;
    }

    const selected = sectionProfiles[anchorIndex].selected;
    const start = Math.min(anchorIndex, clickedIndex);
    const end = Math.max(anchorIndex, clickedIndex);

    for (let index = start; index <= end; index++) {
      sectionProfiles[index].selected = selected;
    }

    return true;
  }

  private getSectionProfiles(section: ProfileSection): LocalAppProfile[] {
    switch (section) {
      case 'running':
        return this.runningProfiles;
      case 'recentlyEdited':
        return this.recentlyEdited;
      case 'all':
        return this.profiles;
    }
  }

  private profileKey(profile: AppProfile): string {
    return `${profile.Source}/${profile.ID}`;
  }

  private isProfileShown(profile: LocalAppProfile): boolean {
    return (
      !profile.Internal ||
      this.expertiseService.currentLevel === ExpertiseLevel.Developer
    );
  }

  private getShownProfiles(): LocalAppProfile[] {
    return this.profiles.filter((profile) => this.isProfileShown(profile));
  }

  private getSelectedShownProfiles(): LocalAppProfile[] {
    return this.profiles.filter(
      (profile) => profile.selected && this.isProfileShown(profile)
    );
  }

  private clearTextSelection() {
    if (
      typeof window === 'undefined' ||
      typeof window.getSelection !== 'function'
    ) {
      return;
    }

    window.getSelection()?.removeAllRanges();
  }

  private applyPendingSearch() {
    if (this.searchTerm === this.appliedSearchTerm) {
      return;
    }

    this.appliedSearchTerm = this.searchTerm;
    this.rebuildProfileLists();
  }

  selectAllShown() {
    this.applyPendingSearch();

    const shownProfiles = this.getShownProfiles();
    if (shownProfiles.length === 0) {
      return;
    }

    this.selectMode = true;
    shownProfiles.forEach((profile) => (profile.selected = true));
    this.selectionAnchor = null;
  }

  deselectAll() {
    this.profiles.forEach((profile) => (profile.selected = false));
    this.selectionAnchor = null;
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
    this.applyPendingSearch();
    const selectedProfiles = this.getSelectedShownProfiles();
    if (selectedProfiles.length < 2) {
      return;
    }

    this.dialog.create(MergeProfileDialogComponent, {
      autoclose: true,
      backdrop: 'light',
      data: selectedProfiles.map((p) => ({
        ...p,
        // Strip HTML tags from Name if it exists (e.g., highlighted search results)
        ...(p.Name ? { Name: this.stripHtmlTags(p.Name) } : {})
      })),
    });

    this.selectMode = false;
  }

  deleteSelectedProfiles() {
    this.applyPendingSearch();
    const selectedProfiles = this.getSelectedShownProfiles();
    if (selectedProfiles.length === 0) {
      return;
    }
    const confirmedKeys = new Set(selectedProfiles.map((p) => this.profileKey(p)));

    this.dialog
      .confirm({
        header: 'Confirm Profile Deletion',
        message: `Are you sure you want to delete all ${selectedProfiles.length} selected profiles?`,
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
        this.applyPendingSearch();
        const profiles = this.getSelectedShownProfiles()
          .filter((p) => confirmedKeys.has(this.profileKey(p)));
        if (profiles.length === 0) {
          return;
        }

        forkJoin(profiles.map((p) => this.profileService.deleteProfile(p))).subscribe({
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
    this.subscription = combineLatest([
      this.profileService.watchProfiles(),
      this.onSearch.pipe(debounceTime(100), startWith('')),
      this.netquery.getActiveProfileIDs().pipe(startWith([] as string[])),
    ]).subscribe(([profiles, searchTerm, activeProfiles]) => {
      this.loading = false;
      this.latestRawProfiles = profiles;
      this.activeProfileIDs = activeProfiles;
      // Profile updates can arrive while the debounced term is older than
      // a filter already applied synchronously by a selection action.
      if (searchTerm === this.searchTerm) {
        this.appliedSearchTerm = searchTerm;
      }
      this.rebuildProfileLists();
    });
  }

  private rebuildProfileLists() {
    const filtered = this.searchService.searchList(
      this.latestRawProfiles,
      this.appliedSearchTerm.trim(),
      {
        ignoreLocation: true,
        ignoreFieldNorm: true,
        threshold: 0.1,
        minMatchCharLength: 3,
        keys: ['Name', 'PresentationPath'],
      }
    );

    const oldProfiles = new Map<string, LocalAppProfile>(
      this.profiles.map((profile) => [this.profileKey(profile), profile])
    );

    // Prepare new, empty lists for our groups
    this.profiles = [];
    this.runningProfiles = [];
    this.recentlyEdited = [];

    // The Recently Edited section covers the past week.
    const recentlyUsedThreshold =
      new Date().valueOf() / 1000 - 60 * 60 * 24 * 7;

    // flatten the filtered profiles, sort them by name and group them into
    // our "app-groups" (active, recentlyUsed, others)
    this.total = filtered.length;
    filtered
      .map((item) => item.item)
      .sort((a, b) => {
        const aName = a.Name.toLocaleLowerCase();
        const bName = b.Name.toLocaleLowerCase();

        if (aName > bName) {
          return 1;
        }

        if (aName < bName) {
          return -1;
        }

        return 0;
      })
      .forEach((profile) => {
        const key = this.profileKey(profile);
        const local: LocalAppProfile = {
          ...profile,
          hasConfigChanges:
            profile.LastEdited > 0 && Object.keys(profile.Config || {}).length > 0,
          selected: oldProfiles.get(key)?.selected ?? false,
        };

        if (this.activeProfileIDs.includes(key)) {
          this.runningProfiles.push(local);
        } else if (profile.LastEdited >= recentlyUsedThreshold) {
          this.recentlyEdited.push(local);
        }

        // we always add the profile to "All Apps"
        this.profiles.push(local);
      });

    this.clearInvalidSelectionAnchor();
    this.changeDetector.markForCheck();
  }

  private clearInvalidSelectionAnchor() {
    const anchor = this.selectionAnchor;
    if (!anchor) {
      return;
    }

    const anchorProfile = this.getSectionProfiles(anchor.section)
      .find((profile) => this.profileKey(profile) === anchor.key);

    if (!anchorProfile || !this.isProfileShown(anchorProfile)) {
      this.selectionAnchor = null;
    }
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
    this.selectionAnchor = null;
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
  }
}
