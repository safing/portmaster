import '@angular/compiler';
import type { ChangeDetectorRef } from '@angular/core';
import type { Router } from '@angular/router';
import {
  type AppProfile,
  type AppProfileService,
  ExpertiseLevel,
  type Netquery,
  SecurityLevel,
} from '@safing/portmaster-api';
import type { SfngDialogService } from '@safing/ui';
import { BehaviorSubject, Subject, of } from 'rxjs';
import { filter, take } from 'rxjs/operators';
import type { ActionIndicatorService } from 'src/app/shared/action-indicator';
import type { ExpertiseService } from 'src/app/shared/expertise';
import { FuzzySearchService } from 'src/app/shared/fuzzySearch';
import { MergeProfileDialogComponent } from './merge-profile-dialog/merge-profile-dialog.component';
import { AppOverviewComponent } from './overview';

function appProfile(id: string, name: string, overrides: Partial<AppProfile> = {}): AppProfile {
  return {
    ID: id,
    Source: 'local',
    Name: name,
    Internal: false,
    PresentationPath: '',
    LinkedPath: '',
    Fingerprints: [],
    Created: 0,
    LastEdited: 0,
    Description: '',
    Warning: '',
    WarningLastUpdated: '',
    Homepage: '',
    Icons: [],
    SecurityLevel: SecurityLevel.Off,
    ...overrides,
  };
}

function clickEvent(shiftKey = false, currentTarget: { checked: boolean } | null = null) {
  return {
    shiftKey,
    currentTarget,
    preventDefault: jasmine.createSpy('preventDefault'),
    stopPropagation: jasmine.createSpy('stopPropagation'),
  } as unknown as MouseEvent;
}

describe('AppOverviewComponent selection', () => {
  let component: AppOverviewComponent;
  let profiles: BehaviorSubject<AppProfile[]>;
  let activeProfiles: BehaviorSubject<string[]>;
  let expertise: { currentLevel: ExpertiseLevel };
  let createDialog: jasmine.Spy;
  let confirmDialog: jasmine.Spy;
  let confirmationResult: Subject<string>;
  let deleteProfile: jasmine.Spy;
  let navigate: jasmine.Spy;

  function selectedIDs() {
    return component.profiles.filter((profile) => profile.selected).map((profile) => profile.ID);
  }

  beforeEach(() => {
    jasmine.clock().install();
    jasmine.clock().mockDate();
    const lastEdited = Math.floor(Date.now() / 1000);
    profiles = new BehaviorSubject([
      appProfile('aurora', 'Browser Aurora'),
      appProfile('core', 'Browser Core', { Internal: true }),
      appProfile('delta', 'Browser Delta'),
      appProfile('editor-a', 'Editor Alpha', { LastEdited: lastEdited }),
      appProfile('editor-b', 'Editor Beta', { LastEdited: lastEdited }),
      appProfile('editor-c', 'Editor Gamma', { LastEdited: lastEdited }),
      appProfile('terminal', 'Terminal'),
    ]);
    activeProfiles = new BehaviorSubject(['local/aurora', 'local/core', 'local/delta']);
    expertise = { currentLevel: ExpertiseLevel.User };
    createDialog = jasmine.createSpy('create');
    confirmationResult = new Subject<string>();
    confirmDialog = jasmine.createSpy('confirm').and.returnValue({
      onClose: confirmationResult,
      onAction(action: string, callback: (result: string) => void) {
        confirmationResult.pipe(filter((result) => result === action), take(1))
          .subscribe(callback);
        return this;
      },
    });
    deleteProfile = jasmine.createSpy('deleteProfile').and.returnValue(of(undefined));
    navigate = jasmine.createSpy('navigate');

    component = new AppOverviewComponent(
      { watchProfiles: () => profiles, deleteProfile } as unknown as AppProfileService,
      { markForCheck: jasmine.createSpy('markForCheck') } as unknown as ChangeDetectorRef,
      new FuzzySearchService(),
      { getActiveProfileIDs: () => activeProfiles } as unknown as Netquery,
      { create: createDialog, confirm: confirmDialog } as unknown as SfngDialogService,
      { success: jasmine.createSpy('success') } as unknown as ActionIndicatorService,
      { navigate } as unknown as Router,
      expertise as unknown as ExpertiseService,
    );
    component.ngOnInit();
  });

  afterEach(() => {
    component.ngOnDestroy();
    jasmine.clock().uninstall();
  });

  it('navigates on an ordinary card click outside selection mode', () => {
    component.handleProfileClick(component.profiles[0], clickEvent(), 'all');

    expect(navigate).toHaveBeenCalledOnceWith(['/app', 'local', 'aurora']);
    expect(component.selectMode).toBeFalse();
    expect(component.selectionAnchor).toBeNull();
    expect(selectedIDs()).toEqual([]);
  });

  it('navigates on Enter with a plain Event outside selection mode', () => {
    component.handleProfileClick(component.profiles[0], new Event('keydown'), 'all');

    expect(navigate).toHaveBeenCalledOnceWith(['/app', 'local', 'aurora']);
    expect(component.selectMode).toBeFalse();
    expect(component.selectionAnchor).toBeNull();
    expect(selectedIDs()).toEqual([]);
  });

  it('enters selection mode and anchors the card on Shift+Click without navigating', () => {
    const event = clickEvent(true);
    component.handleProfileClick(component.runningProfiles[0], event, 'running');

    expect(component.selectMode).toBeTrue();
    expect(component.selectionAnchor).toEqual({ section: 'running', key: 'local/aurora' });
    expect(selectedIDs()).toEqual(['aurora']);
    expect(event.preventDefault).toHaveBeenCalled();
    expect(navigate).not.toHaveBeenCalled();
  });

  const sections = [
    { section: 'running', list: 'runningProfiles', start: 0, end: 2 },
    { section: 'recentlyEdited', list: 'recentlyEdited', start: 0, end: 2 },
    { section: 'all', list: 'profiles', start: 1, end: 4 },
  ] as const;

  for (const { section, list, start, end } of sections) {
    it(`selects the inclusive range forward and backward in the ${section} section`, () => {
      expertise.currentLevel = ExpertiseLevel.Developer;
      const sectionProfiles = component[list];
      const expectedIDs = sectionProfiles.slice(start, end + 1).map((profile) => profile.ID);
      component.selectMode = true;

      component.handleProfileClick(sectionProfiles[start], clickEvent(), section);
      component.handleProfileClick(sectionProfiles[end], clickEvent(true), section);
      expect(selectedIDs()).toEqual(expectedIDs);

      component.deselectAll();
      component.handleProfileClick(sectionProfiles[end], clickEvent(), section);
      component.handleProfileClick(sectionProfiles[start], clickEvent(true), section);
      expect(selectedIDs()).toEqual(expectedIDs);
    });
  }

  it('deselects the range when the anchor was unchecked', () => {
    component.selectAllShown();
    const [first, , last] = component.recentlyEdited;
    component.handleProfileClick(first, clickEvent(), 'recentlyEdited');
    component.handleProfileClick(last, clickEvent(true), 'recentlyEdited');

    expect(selectedIDs()).toEqual(['aurora', 'delta', 'terminal']);
  });

  it('uses checkbox clicks to set the anchor and extend the range', () => {
    component.selectMode = true;
    const [first, , last] = component.recentlyEdited;
    component.handleProfileClick(last, clickEvent(), 'recentlyEdited');
    const anchorClick = clickEvent(false, { checked: true });
    component.handleCheckboxClick(first, anchorClick, 'recentlyEdited');
    expect(component.selectionAnchor).toEqual({ section: 'recentlyEdited', key: 'local/editor-a' });

    // The browser has toggled the previously checked endpoint off before dispatch.
    const checkbox = { checked: false };
    const rangeClick = clickEvent(true, checkbox);
    component.handleCheckboxClick(last, rangeClick, 'recentlyEdited');

    expect(selectedIDs()).toEqual(['editor-a', 'editor-b', 'editor-c']);
    expect(checkbox.checked).toBeTrue();
    expect(anchorClick.stopPropagation).toHaveBeenCalled();
    expect(rangeClick.stopPropagation).toHaveBeenCalled();
    expect(rangeClick.preventDefault).not.toHaveBeenCalled();
    expect(navigate).not.toHaveBeenCalled();
  });

  it('toggles one profile and starts a new anchor when Shift+Click crosses sections', () => {
    expertise.currentLevel = ExpertiseLevel.Developer;
    const [first, middle, last] = component.runningProfiles;
    component.handleProfileClick(first, clickEvent(true), 'all');
    component.handleCheckboxClick(last, clickEvent(true), 'running');

    expect(selectedIDs()).toEqual(['aurora', 'delta']);
    expect(component.selectionAnchor).toEqual({ section: 'running', key: 'local/delta' });

    component.handleProfileClick(middle, clickEvent(true), 'running');
    expect(selectedIDs()).toEqual(['aurora', 'core', 'delta']);
  });

  it('skips hidden Internal profiles within a range and when selecting all shown', () => {
    expertise.currentLevel = ExpertiseLevel.Expert;
    const [first, hidden, last] = component.runningProfiles;
    component.handleProfileClick(first, clickEvent(true), 'running');
    component.handleProfileClick(last, clickEvent(true), 'running');
    expect(selectedIDs()).toEqual(['aurora', 'delta']);
    expect(hidden.selected).toBeFalse();

    component.selectAllShown();
    expect(selectedIDs()).toEqual(['aurora', 'delta', 'editor-a', 'editor-b', 'editor-c', 'terminal']);
    expect(component.shownProfileCount).toBe(6);
    expect(component.selectedProfileCount).toBe(6);
    expect(component.allShownProfilesSelected).toBeTrue();
  });

  it('selects only shown search matches and drops selections outside the results', () => {
    component.selectMode = true;
    component.handleProfileClick(component.profiles[6], clickEvent(), 'all');
    component.searchApps(' Browser ');
    expect(component.selectionAnchor).toBeNull();
    expect(component.isSearchFiltered).toBeFalse();
    jasmine.clock().tick(100);

    expect(component.isSearchFiltered).toBeTrue();
    expect(component.shownProfileCount).toBe(2);
    component.selectAllShown();
    expect(selectedIDs()).toEqual(['aurora', 'delta']);
    expect(component.allShownProfilesSelected).toBeTrue();

    component.searchApps('');
    jasmine.clock().tick(100);
    expect(component.shownProfileCount).toBe(6);
    expect(selectedIDs()).toEqual(['aurora', 'delta']);
    expect(component.allShownProfilesSelected).toBeFalse();
  });

  it('applies pending search before selecting and keeps that filter across profile updates', () => {
    component.searchApps('Browser');
    expect(component.appliedSearchTerm).toBe('');
    expect(component.shownProfileCount).toBe(6);

    component.selectAllShown();
    expect(component.appliedSearchTerm).toBe('Browser');
    expect(component.selectMode).toBeTrue();
    expect(selectedIDs()).toEqual(['aurora', 'delta']);

    profiles.next([...profiles.value, appProfile('mail', 'Mail')]);
    activeProfiles.next(['local/delta', 'local/terminal']);
    expect(component.profiles.map((profile) => profile.ID)).toEqual(['aurora', 'core', 'delta']);
    expect(component.runningProfiles.map((profile) => profile.ID)).toEqual(['delta']);

    jasmine.clock().tick(100);
    expect(selectedIDs()).toEqual(['aurora', 'delta']);
  });

  for (const { selectMode, shiftKey, gesture } of [
    { selectMode: true, shiftKey: false, gesture: 'click in selection mode' },
    { selectMode: false, shiftKey: true, gesture: 'Shift+Click' },
  ]) {
    it(`ignores a card ${gesture} when a pending search filters out the profile`, () => {
      component.selectMode = selectMode;
      const terminal = component.profiles[6];
      component.searchApps('Browser');

      component.handleProfileClick(terminal, clickEvent(shiftKey), 'all');

      expect(component.appliedSearchTerm).toBe('Browser');
      expect(terminal.selected).toBeFalse();
      expect(component.selectMode).toBe(selectMode);
      expect(component.selectionAnchor).toBeNull();
      expect(navigate).not.toHaveBeenCalled();
    });
  }

  it('clears the checkbox when a pending search filters out the clicked profile', () => {
    component.selectMode = true;
    const terminal = component.profiles[6];
    const checkbox = { checked: true };
    component.searchApps('Browser');

    component.handleCheckboxClick(terminal, clickEvent(false, checkbox), 'all');

    expect(component.appliedSearchTerm).toBe('Browser');
    expect(checkbox.checked).toBeFalse();
    expect(terminal.selected).toBeFalse();
    expect(component.selectionAnchor).toBeNull();
  });

  it('selects the rebuilt matching profile on a card click during the debounce', () => {
    const aurora = component.runningProfiles[0];
    component.searchApps('Browser');

    component.handleProfileClick(aurora, clickEvent(true), 'running');

    expect(component.appliedSearchTerm).toBe('Browser');
    expect(aurora.selected).toBeFalse();
    expect(component.runningProfiles[0]).not.toBe(aurora);
    expect(selectedIDs()).toEqual(['aurora']);
    expect(component.selectionAnchor).toEqual({ section: 'running', key: 'local/aurora' });
  });

  it('synchronizes a clicked checkbox with the rebuilt matching profile during the debounce', () => {
    component.selectMode = true;
    const aurora = component.runningProfiles[0];
    const checkbox = { checked: true };
    component.searchApps('Browser');

    component.handleCheckboxClick(aurora, clickEvent(false, checkbox), 'running');

    expect(component.appliedSearchTerm).toBe('Browser');
    expect(aurora.selected).toBeFalse();
    expect(component.runningProfiles[0]).not.toBe(aurora);
    expect(selectedIDs()).toEqual(['aurora']);
    expect(checkbox.checked).toBeTrue();
  });

  it('includes matching Internal profiles at Developer level', () => {
    expertise.currentLevel = ExpertiseLevel.Developer;
    component.searchApps('Browser');
    component.selectAllShown();

    expect(component.shownProfileCount).toBe(3);
    expect(selectedIDs()).toEqual(['aurora', 'core', 'delta']);
  });

  it('applies the three-character threshold to the trimmed search term', () => {
    component.searchApps(' Br ');
    component.selectAllShown();

    expect(component.isSearchFiltered).toBeFalse();
    expect(component.shownProfileCount).toBe(6);
    expect(component.selectedProfileCount).toBe(6);
  });

  it('leaves selection mode off when the only matching profile is hidden', () => {
    component.searchApps('Browser Core');
    component.selectAllShown();

    expect(component.isSearchFiltered).toBeTrue();
    expect(component.shownProfileCount).toBe(0);
    expect(component.allShownProfilesSelected).toBeFalse();
    expect(component.selectMode).toBeFalse();
    expect(selectedIDs()).toEqual([]);
  });

  it('clears selections and the anchor when deselecting or exiting selection mode', () => {
    component.handleProfileClick(component.profiles[0], clickEvent(true), 'all');
    component.deselectAll();
    expect(selectedIDs()).toEqual([]);
    expect(component.selectionAnchor).toBeNull();
    expect(component.selectMode).toBeTrue();

    component.handleProfileClick(component.profiles[0], clickEvent(), 'all');
    component.selectMode = false;
    expect(selectedIDs()).toEqual([]);
    expect(component.selectionAnchor).toBeNull();
  });

  it('skips deletion and merge with zero shown selections, and merge with one', () => {
    expertise.currentLevel = ExpertiseLevel.Developer;
    component.handleProfileClick(component.profiles[1], clickEvent(true), 'all');
    expertise.currentLevel = ExpertiseLevel.User;

    expect(component.selectedProfileCount).toBe(0);
    component.deleteSelectedProfiles();
    component.openMergeDialog();
    expect(confirmDialog).not.toHaveBeenCalled();
    expect(deleteProfile).not.toHaveBeenCalled();
    expect(createDialog).not.toHaveBeenCalled();

    component.handleProfileClick(component.profiles[0], clickEvent(), 'all');
    expect(component.selectedProfileCount).toBe(1);
    component.openMergeDialog();
    expect(createDialog).not.toHaveBeenCalled();
  });

  it('passes only shown selected search matches to merge with plain names', () => {
    expertise.currentLevel = ExpertiseLevel.Developer;
    component.selectAllShown();
    expertise.currentLevel = ExpertiseLevel.User;
    component.searchApps('Browser');
    component.openMergeDialog();

    expect(createDialog).toHaveBeenCalledOnceWith(
      MergeProfileDialogComponent,
      jasmine.objectContaining({
        data: [
          jasmine.objectContaining({ ID: 'aurora', Name: 'Browser Aurora' }),
          jasmine.objectContaining({ ID: 'delta', Name: 'Browser Delta' }),
        ],
      }),
    );
    expect(component.selectMode).toBeFalse();
  });

  it('deletes only confirmed selections still shown when the confirmation is accepted', () => {
    expertise.currentLevel = ExpertiseLevel.Developer;
    component.selectAllShown();
    expertise.currentLevel = ExpertiseLevel.User;
    component.searchApps('Browser');
    component.deleteSelectedProfiles();

    expect(confirmDialog).toHaveBeenCalledOnceWith(jasmine.objectContaining({
      message: 'Are you sure you want to delete all 2 selected profiles?',
    }));
    expect(deleteProfile).not.toHaveBeenCalled();

    component.searchApps('Browser Delta');
    confirmationResult.next('yes');
    expect(deleteProfile).toHaveBeenCalledOnceWith(jasmine.objectContaining({ ID: 'delta' }));
    expect(component.selectMode).toBeFalse();
  });
});
