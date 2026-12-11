import { ScrollDispatcher } from '@angular/cdk/overlay';
import { ChangeDetectorRef, ElementRef } from '@angular/core';
import {
  ConfigService,
  ExpertiseLevelNumber,
  OptionType,
  PortapiService,
  ReleaseLevel,
  StringArraySetting,
} from '@safing/portmaster-api';
import { SfngDialogService } from '@safing/ui';
import { of } from 'rxjs';
import { StatusService } from 'src/app/services';
import { ActionIndicatorService } from '../action-indicator';
import { FuzzySearchService } from '../fuzzySearch';
import { ConfigSettingsViewComponent } from './config-settings';
import {
  GenericSettingComponent,
  SaveSettingEvent,
} from './generic-setting/generic-setting';

function makeStringArraySetting(
  key: string,
  name: string,
  defaultValue: string[]
): StringArraySetting {
  return {
    Key: key,
    Name: name,
    OptType: OptionType.StringArray,
    DefaultValue: defaultValue,
    ExpertiseLevel: ExpertiseLevelNumber.user,
    ReleaseLevel: ReleaseLevel.Stable,
    Annotations: {},
  };
}

function createSettingsView() {
  const search = new FuzzySearchService();
  const status = { trackSubsystem: () => '' } as unknown as StatusService;
  const config = { watch: () => of('stable') } as unknown as ConfigService;
  const comp = new ConfigSettingsViewComponent(
    status,
    config,
    new ElementRef({}),
    {} as ChangeDetectorRef,
    {} as ScrollDispatcher,
    search,
    {} as ActionIndicatorService,
    {} as PortapiService,
    {} as SfngDialogService
  );

  return { comp, search };
}

function displayedSetting(
  comp: ConfigSettingsViewComponent,
  key: string
): StringArraySetting {
  return comp.others?.find((setting) => setting.Key === key) as StringArraySetting;
}

function createGenericEditor(destroyCallbacks: Array<() => void>) {
  return new GenericSettingComponent<StringArraySetting>(
    {} as any,
    { networkRatingEnabled$: of(false) } as any,
    {} as any,
    {} as any,
    { markForCheck: () => undefined } as any,
    {} as any,
    { profile$: of(null) } as any,
    {} as any,
    {
      onDestroy: (callback: () => void) => {
        destroyCallbacks.push(callback);
        return () => undefined;
      },
    } as any
  );
}

describe('ConfigSettingsViewComponent', () => {
  it('keeps editable settings isolated when fuzzy search reuses the source setting', () => {
    const source: StringArraySetting = {
      Key: 'example/servers',
      Name: 'Servers',
      OptType: OptionType.StringArray,
      DefaultValue: ['default.example'],
      ExpertiseLevel: ExpertiseLevelNumber.user,
      ReleaseLevel: ReleaseLevel.Stable,
      Annotations: {},
    };
    const { comp, search } = createSettingsView();
    const clock = jasmine.clock();
    clock.install();
    clock.mockDate();

    try {
      expect(search.searchList([source], '')[0].item).toBe(source);

      comp.availableSettings = [source];
      comp.ngOnInit();
      clock.tick(260);

      const editable = comp.others?.[0] as StringArraySetting;
      expect(editable).toEqual(source);
      expect(editable).not.toBe(source);

      // Unlocking a default assigns Value on the setting passed to the editor.
      editable.Value = editable.DefaultValue;
      editable.Value.push('added.example');

      expect(source.Value).toBeUndefined();
      expect(source.DefaultValue).toEqual(['default.example']);
    } finally {
      comp.ngOnDestroy();
      clock.uninstall();
    }
  });

  it('preserves a pending edit in setting B when setting A completes saving during the save debounce', () => {
    const settingA = makeStringArraySetting('example/a', 'Setting A', [
      'a-default.example',
    ]);
    const settingB = makeStringArraySetting('example/b', 'Setting B', [
      'b-default.example',
    ]);
    const { comp } = createSettingsView();
    const destroyCallbacks: Array<() => void> = [];
    const editor = createGenericEditor(destroyCallbacks);
    const saveEvents: SaveSettingEvent<StringArraySetting>[] = [];
    const saveSub = comp.save.subscribe((event) => saveEvents.push(event));
    const clock = jasmine.clock();
    clock.install();
    clock.mockDate();

    try {
      comp.availableSettings = [settingA, settingB];
      comp.ngOnInit();
      clock.tick(260);

      const editableA = displayedSetting(comp, settingA.Key);
      const editableB = displayedSetting(comp, settingB.Key);
      expect(editableA).not.toBe(settingA);
      expect(editableB).not.toBe(settingB);

      editor.ngOnInit();
      editor.setting = editableB;
      saveSub.add(editor.save.subscribe((event) => comp.saveSetting(event, editableB)));
      const userEdit = ['user-edit.example'];
      editor.updateValue(userEdit, true);

      clock.tick(100);

      const savedA: StringArraySetting = {
        ...settingA,
        Value: ['a-saved.example'],
      };
      comp.availableSettings = [savedA, settingB];
      clock.tick(260);

      const rebuiltA = displayedSetting(comp, settingA.Key);
      const rebuiltB = displayedSetting(comp, settingB.Key);
      expect(rebuiltA).not.toBe(editableA);
      expect(rebuiltA.Value).toEqual(['a-saved.example']);
      expect(rebuiltB).toBe(editableB);
      // Angular updates the input on the existing editor only when its reference changes.
      if (rebuiltB !== editableB) {
        editor.setting = rebuiltB;
      }

      expect(editor.setting).toBe(editableB);
      expect(editor._currentValue).toEqual(userEdit);
      expect(saveEvents.length).toBe(0);

      clock.tick(139);
      expect(saveEvents.length).toBe(0);
      clock.tick(1);

      expect(saveEvents.length).toBe(1);
      expect(saveEvents[0].key).toBe(settingB.Key);
      expect(saveEvents[0].value).toEqual(userEdit);
      expect(editableB.Value).toEqual(userEdit);
      expect(saveEvents[0].value).not.toBe(userEdit);
      if (editableB.Value !== undefined) {
        expect(saveEvents[0].value).not.toBe(editableB.Value);
      }
    } finally {
      saveSub.unsubscribe();
      destroyCallbacks.forEach((callback) => callback());
      comp.ngOnDestroy();
      clock.uninstall();
    }
  });

  it('refreshes the editable clone when Value and GlobalDefault change in place on the source setting', () => {
    const source = makeStringArraySetting('example/app-setting', 'App setting', [
      'default.example',
    ]);
    const unchanged = makeStringArraySetting('example/unchanged', 'Unchanged', [
      'unchanged.example',
    ]);
    const { comp } = createSettingsView();
    const clock = jasmine.clock();
    clock.install();
    clock.mockDate();

    try {
      comp.availableSettings = [source, unchanged];
      comp.ngOnInit();
      clock.tick(260);

      const first = displayedSetting(comp, source.Key);
      const firstUnchanged = displayedSetting(comp, unchanged.Key);
      expect(first).not.toBe(source);

      source.Value = ['app.example'];
      source.GlobalDefault = ['global.example'];
      comp.availableSettings = [source, unchanged];
      clock.tick(260);

      const refreshed = displayedSetting(comp, source.Key);
      const refreshedUnchanged = displayedSetting(comp, unchanged.Key);
      expect(refreshed).not.toBe(first);
      expect(refreshed).not.toBe(source);
      expect(refreshed.Value).toEqual(['app.example']);
      expect(refreshed.GlobalDefault).toEqual(['global.example']);
      expect(refreshedUnchanged).toBe(firstUnchanged);
    } finally {
      comp.ngOnDestroy();
      clock.uninstall();
    }
  });

  it('discards unsaved edits when search hides a setting and then shows it again', () => {
    const source = makeStringArraySetting('example/servers', 'Servers', [
      'default.example',
    ]);
    const { comp } = createSettingsView();
    const clock = jasmine.clock();
    clock.install();
    clock.mockDate();

    try {
      comp.availableSettings = [source];
      comp.ngOnInit();
      clock.tick(260);

      const editable = displayedSetting(comp, source.Key);
      editable.Value = editable.DefaultValue;
      editable.Value.push('unsaved.example');

      comp.searchTerm = 'firewall';
      clock.tick(260);
      expect(displayedSetting(comp, source.Key)).toBeUndefined();

      comp.searchTerm = '';
      clock.tick(260);

      const refreshed = displayedSetting(comp, source.Key);
      expect(refreshed).not.toBe(editable);
      expect(refreshed).toEqual(source);
      expect(refreshed.Value).toBeUndefined();
      expect(refreshed.DefaultValue).toEqual(['default.example']);
    } finally {
      comp.ngOnDestroy();
      clock.uninstall();
    }
  });
});
