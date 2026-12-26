import {
  ChangeDetectionStrategy,
  ChangeDetectorRef,
  Component,
  DestroyRef,
  OnInit,
  TrackByFunction,
  inject,
} from '@angular/core';
import { takeUntilDestroyed } from '@angular/core/rxjs-interop';
import {
  CleanupDeadProfilesResult,
  DeadProfile,
  PortapiService,
} from '@safing/portmaster-api';
import { SFNG_DIALOG_REF, SfngDialogRef } from '@safing/ui';
import { ActionIndicatorService } from 'src/app/shared/action-indicator';

export interface SelectableDeadProfile {
  readonly profile: DeadProfile;
  selected: boolean;
}

type DialogState =
  | { readonly kind: 'loading' }
  | { readonly kind: 'error'; readonly message: string }
  | { readonly kind: 'ready'; readonly items: SelectableDeadProfile[] }
  | { readonly kind: 'deleting'; readonly items: SelectableDeadProfile[] };

@Component({
  selector: 'app-cleanup-profiles-dialog',
  templateUrl: './cleanup-profiles-dialog.component.html',
  changeDetection: ChangeDetectionStrategy.OnPush,
  styles: [
    `
      :host {
        @apply flex flex-col gap-3 justify-start;
        width: min(38rem, 90vw);
        max-height: 80vh;
      }
    `,
  ],
})
export class CleanupProfilesDialogComponent implements OnInit {
  readonly dialogRef: SfngDialogRef<
    CleanupProfilesDialogComponent,
    CleanupDeadProfilesResult | undefined
  > = inject(SFNG_DIALOG_REF);

  private readonly portapi = inject(PortapiService);
  private readonly uai = inject(ActionIndicatorService);
  private readonly cdr = inject(ChangeDetectorRef);
  private readonly destroyRef = inject(DestroyRef);

  state: DialogState = { kind: 'loading' };
  filterTerm = '';

  trackItem: TrackByFunction<SelectableDeadProfile> = (_, item) =>
    item.profile.scopedID;

  ngOnInit(): void {
    this.loadDeadProfiles();
  }

  get allItems(): SelectableDeadProfile[] {
    return this.state.kind === 'ready' || this.state.kind === 'deleting'
      ? this.state.items
      : [];
  }

  get visibleItems(): SelectableDeadProfile[] {
    const items = this.allItems;
    const term = this.filterTerm.trim().toLocaleLowerCase();
    if (!term) {
      return items;
    }

    return items.filter(({ profile }) => {
      if (profile.name.toLocaleLowerCase().includes(term)) {
        return true;
      }
      if (profile.presentationPath.toLocaleLowerCase().includes(term)) {
        return true;
      }
      return profile.missingPaths.some((p) =>
        p.toLocaleLowerCase().includes(term)
      );
    });
  }

  get selectedCount(): number {
    return this.allItems.reduce(
      (count, item) => (item.selected ? count + 1 : count),
      0
    );
  }

  get untouchedCount(): number {
    return this.allItems.reduce(
      (count, item) => (!item.profile.hasCustomSettings ? count + 1 : count),
      0
    );
  }

  get customSettingsCount(): number {
    return this.allItems.reduce(
      (count, item) => (item.profile.hasCustomSettings ? count + 1 : count),
      0
    );
  }

  get selectedCustomSettingsCount(): number {
    return this.allItems.reduce(
      (count, item) =>
        item.selected && item.profile.hasCustomSettings ? count + 1 : count,
      0
    );
  }

  get isBusy(): boolean {
    return this.state.kind === 'deleting';
  }

  get errorMessage(): string {
    return this.state.kind === 'error' ? this.state.message : '';
  }

  loadDeadProfiles(): void {
    this.state = { kind: 'loading' };
    this.cdr.markForCheck();

    this.portapi
      .getDeadProfiles()
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe({
        next: (profiles) => {
          const sorted = [...profiles].sort((a, b) => {
            if (a.hasCustomSettings !== b.hasCustomSettings) {
              return a.hasCustomSettings ? 1 : -1;
            }
            const nameCmp = a.name
              .toLocaleLowerCase()
              .localeCompare(b.name.toLocaleLowerCase());
            if (nameCmp !== 0) {
              return nameCmp;
            }
            return a.presentationPath.localeCompare(
              b.presentationPath,
              undefined,
              { numeric: true }
            );
          });

          this.state = {
            kind: 'ready',
            items: sorted.map((profile) => ({
              profile,
              selected: !profile.hasCustomSettings,
            })),
          };
          this.cdr.markForCheck();
        },
        error: (err) => {
          this.state = {
            kind: 'error',
            message: this.uai.getErrorMessage(err),
          };
          this.cdr.markForCheck();
        },
      });
  }

  selectUntouched(): void {
    if (this.state.kind !== 'ready') {
      return;
    }
    this.state.items.forEach((item) => {
      item.selected = !item.profile.hasCustomSettings;
    });
    this.cdr.markForCheck();
  }

  selectAll(): void {
    if (this.state.kind !== 'ready') {
      return;
    }
    this.state.items.forEach((item) => {
      item.selected = true;
    });
    this.cdr.markForCheck();
  }

  selectNone(): void {
    if (this.state.kind !== 'ready') {
      return;
    }
    this.state.items.forEach((item) => {
      item.selected = false;
    });
    this.cdr.markForCheck();
  }

  toggleItem(item: SelectableDeadProfile): void {
    if (this.state.kind !== 'ready') {
      return;
    }
    item.selected = !item.selected;
    this.cdr.markForCheck();
  }

  deleteSelected(): void {
    if (this.state.kind !== 'ready') {
      return;
    }

    const selected = this.state.items
      .filter((item) => item.selected)
      .map(({ profile: { scopedID, revision } }) => ({ scopedID, revision }));

    if (selected.length === 0) {
      return;
    }

    const items = this.state.items;
    this.state = { kind: 'deleting', items };
    this.cdr.markForCheck();

    this.portapi
      .cleanupDeadProfiles(selected)
      .pipe(takeUntilDestroyed(this.destroyRef))
      .subscribe({
        next: (result) => {
          const deletedCount = result.deleted?.length ?? 0;
          const skippedCount = result.skipped?.length ?? 0;
          const failedCount = result.failed?.length ?? 0;

          if (failedCount > 0) {
            this.uai.error(
              'Dead Profile Cleanup Incomplete',
              `Deleted ${deletedCount}, skipped ${skippedCount}, failed ${failedCount}.`
            );
          } else if (deletedCount === 0 && skippedCount > 0) {
            this.uai.info(
              'No Profiles Deleted',
              `${skippedCount} profile(s) were skipped because they changed or their apps are in use again.`
            );
          } else if (skippedCount > 0) {
            this.uai.success(
              'Dead Profiles Cleaned Up',
              `Deleted ${deletedCount} profile(s); ${skippedCount} skipped.`
            );
          } else {
            this.uai.success(
              'Dead Profiles Cleaned Up',
              `Deleted ${deletedCount} dead profile${deletedCount === 1 ? '' : 's'}.`
            );
          }

          this.dialogRef.close(result);
        },
        error: (err) => {
          this.state = { kind: 'ready', items };
          this.uai.error(
            'Failed To Clean Up Dead Profiles',
            this.uai.getErrorMessage(err)
          );
          this.cdr.markForCheck();
        },
      });
  }
}
