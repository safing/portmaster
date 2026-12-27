import { ComponentFixture, TestBed } from '@angular/core/testing';
import { FormsModule } from '@angular/forms';
import {
  CleanupDeadProfilesResult,
  DeadProfile,
  PortapiService,
} from '@safing/portmaster-api';
import { SFNG_DIALOG_REF, SfngTooltipModule } from '@safing/ui';
import { Subject, of, throwError } from 'rxjs';
import { ActionIndicatorService } from 'src/app/shared/action-indicator';
import { LoadingComponent } from 'src/app/shared/loading';
import { CleanupProfilesDialogComponent } from './cleanup-profiles-dialog.component';

describe('CleanupProfilesDialogComponent', () => {
  let fixture: ComponentFixture<CleanupProfilesDialogComponent>;
  let component: CleanupProfilesDialogComponent;
  let portapiSpy: jasmine.SpyObj<PortapiService>;
  let dialogRefSpy: { close: jasmine.Spy };
  let actionIndicatorSpy: jasmine.SpyObj<ActionIndicatorService>;

  const sampleProfiles: DeadProfile[] = [
    {
      id: 'custom-1',
      source: 'local',
      scopedID: 'local/custom-1',
      name: 'Alpha Custom App',
      presentationPath: 'C:\\Program Files\\Alpha\\alpha.exe',
      missingPaths: ['C:\\Program Files\\Alpha\\alpha.exe'],
      hasCustomSettings: true,
      created: 1700000000,
      lastEdited: 1700000500,
      revision: 'rev-1',
    },
    {
      id: 'untouched-2',
      source: 'local',
      scopedID: 'local/untouched-2',
      name: 'LogiOptions+ Updater',
      presentationPath: 'C:\\Program Files\\Logi\\1.82\\updater.exe',
      missingPaths: ['C:\\Program Files\\Logi\\1.82\\updater.exe'],
      hasCustomSettings: false,
      created: 1700000100,
      lastEdited: 0,
      revision: 'rev-2',
    },
    {
      id: 'untouched-1',
      source: 'local',
      scopedID: 'local/untouched-1',
      name: 'Beta Installer',
      presentationPath: 'C:\\Users\\test\\AppData\\Local\\Temp\\beta.exe',
      missingPaths: [
        'C:\\Users\\test\\AppData\\Local\\Temp\\beta.exe',
        'C:\\Users\\test\\AppData\\Local\\Temp\\beta2.exe',
      ],
      hasCustomSettings: false,
      created: 1700000200,
      lastEdited: 0,
      revision: 'rev-3',
    },
  ];

  beforeEach(async () => {
    portapiSpy = jasmine.createSpyObj<PortapiService>('PortapiService', [
      'getDeadProfiles',
      'cleanupDeadProfiles',
    ]);
    dialogRefSpy = { close: jasmine.createSpy('close') };
    actionIndicatorSpy = jasmine.createSpyObj<ActionIndicatorService>(
      'ActionIndicatorService',
      ['success', 'error', 'info', 'getErrorMessage']
    );
    actionIndicatorSpy.getErrorMessage.and.callFake((err: unknown) =>
      err instanceof Error ? err.message : String(err)
    );

    await TestBed.configureTestingModule({
      declarations: [CleanupProfilesDialogComponent, LoadingComponent],
      imports: [FormsModule, SfngTooltipModule],
      providers: [
        { provide: PortapiService, useValue: portapiSpy },
        { provide: SFNG_DIALOG_REF, useValue: dialogRefSpy },
        { provide: ActionIndicatorService, useValue: actionIndicatorSpy },
      ],
    }).compileComponents();
  });

  function createComponent() {
    fixture = TestBed.createComponent(CleanupProfilesDialogComponent);
    component = fixture.componentInstance;
    fixture.detectChanges();
  }

  it('sorts untouched profiles first and leaves custom-settings profiles unchecked by default', () => {
    portapiSpy.getDeadProfiles.and.returnValue(of(sampleProfiles));

    createComponent();

    expect(component.state.kind).toBe('ready');
    expect(component.allItems.map((i) => i.profile.scopedID)).toEqual([
      'local/untouched-1',
      'local/untouched-2',
      'local/custom-1',
    ]);
    expect(component.allItems.map((i) => i.selected)).toEqual([
      true,
      true,
      false,
    ]);
    expect(component.selectedCount).toBe(2);
    expect(component.untouchedCount).toBe(2);
    expect(component.customSettingsCount).toBe(1);
    expect(component.selectedCustomSettingsCount).toBe(0);
  });

  it('sorts profiles with the same name by path, in version order', () => {
    const versions = ['1.10', '1.9', '1.82'].map((version) => ({
      ...sampleProfiles[1],
      id: `v${version}`,
      scopedID: `local/v${version}`,
      presentationPath: `C:\\Program Files\\Logi\\${version}\\updater.exe`,
    }));
    portapiSpy.getDeadProfiles.and.returnValue(of(versions));
    createComponent();

    expect(component.allItems.map((i) => i.profile.scopedID)).toEqual([
      'local/v1.9',
      'local/v1.10',
      'local/v1.82',
    ]);
  });

  it('filters dead profiles by name and missing path', () => {
    portapiSpy.getDeadProfiles.and.returnValue(of(sampleProfiles));
    createComponent();

    component.filterTerm = 'logi';
    expect(component.visibleItems.map((i) => i.profile.scopedID)).toEqual([
      'local/untouched-2',
    ]);

    component.filterTerm = 'beta2.exe';
    expect(component.visibleItems.map((i) => i.profile.scopedID)).toEqual([
      'local/untouched-1',
    ]);
  });

  it('supports selectAll, selectNone, and selectUntouched helpers', () => {
    portapiSpy.getDeadProfiles.and.returnValue(of(sampleProfiles));
    createComponent();

    component.selectAll();
    expect(component.selectedCount).toBe(3);
    expect(component.selectedCustomSettingsCount).toBe(1);

    component.selectNone();
    expect(component.selectedCount).toBe(0);

    component.selectUntouched();
    expect(component.selectedCount).toBe(2);
    expect(component.selectedCustomSettingsCount).toBe(0);
  });

  it('deletes only selected profiles and closes with the server result', () => {
    portapiSpy.getDeadProfiles.and.returnValue(of(sampleProfiles));
    const result: CleanupDeadProfilesResult = {
      deleted: ['local/untouched-1', 'local/untouched-2'],
      skipped: [],
      failed: [],
    };
    portapiSpy.cleanupDeadProfiles.and.returnValue(of(result));

    createComponent();
    component.deleteSelected();

    expect(portapiSpy.cleanupDeadProfiles).toHaveBeenCalledWith([
      { scopedID: 'local/untouched-1', revision: 'rev-3' },
      { scopedID: 'local/untouched-2', revision: 'rev-2' },
    ]);
    expect(actionIndicatorSpy.success).toHaveBeenCalledWith(
      'Dead Profiles Cleaned Up',
      'Deleted 2 dead profiles.'
    );
    expect(dialogRefSpy.close).toHaveBeenCalledWith(result);
  });

  it('recovers to ready state on delete error without losing selection', () => {
    portapiSpy.getDeadProfiles.and.returnValue(of(sampleProfiles));
    const deleteSubject = new Subject<CleanupDeadProfilesResult>();
    portapiSpy.cleanupDeadProfiles.and.returnValue(deleteSubject.asObservable());

    createComponent();
    component.deleteSelected();
    expect(component.state.kind).toBe('deleting');

    deleteSubject.error(new Error('backend unavailable'));

    expect(component.state.kind).toBe('ready');
    expect(component.selectedCount).toBe(2);
    expect(actionIndicatorSpy.error).toHaveBeenCalledWith(
      'Failed To Clean Up Dead Profiles',
      'backend unavailable'
    );
    expect(dialogRefSpy.close).not.toHaveBeenCalled();
  });

  it('can be closed while scanning, but not while deleting', () => {
    portapiSpy.getDeadProfiles.and.returnValue(new Subject<DeadProfile[]>());
    createComponent();
    const closeIcon = () =>
      fixture.nativeElement.querySelector('header svg') as SVGElement;

    closeIcon().dispatchEvent(new MouseEvent('click'));
    expect(dialogRefSpy.close).toHaveBeenCalledTimes(1);

    portapiSpy.getDeadProfiles.and.returnValue(of(sampleProfiles));
    portapiSpy.cleanupDeadProfiles.and.returnValue(
      new Subject<CleanupDeadProfilesResult>()
    );
    component.loadDeadProfiles();
    component.deleteSelected();
    closeIcon().dispatchEvent(new MouseEvent('click'));
    expect(dialogRefSpy.close).toHaveBeenCalledTimes(1);
  });

  it('shows error state when scanning fails and retries cleanly', () => {
    portapiSpy.getDeadProfiles.and.returnValues(
      throwError(() => new Error('scan failed')),
      of([])
    );

    createComponent();
    expect(component.state.kind).toBe('error');
    expect(component.errorMessage).toBe('scan failed');

    component.loadDeadProfiles();
    expect(component.state.kind).toBe('ready');
    expect(component.allItems.length).toBe(0);
  });
});
