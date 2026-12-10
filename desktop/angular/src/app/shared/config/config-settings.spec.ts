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
});
