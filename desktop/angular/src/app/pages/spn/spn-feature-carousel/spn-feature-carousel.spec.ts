import { ChangeDetectorRef, QueryList } from '@angular/core';
import { SfngTabComponent, SfngTabGroupComponent } from '@safing/ui';
import { SPNFeatureCarouselComponent } from './spn-feature-carousel';

describe('SPNFeatureCarouselComponent', () => {
  let component: SPNFeatureCarouselComponent;
  let activateTab: jasmine.Spy;
  let originalDirection: string;

  beforeEach(() => {
    originalDirection = document.documentElement.dir;
    const cdr = jasmine.createSpyObj<ChangeDetectorRef>('ChangeDetectorRef', ['markForCheck']);
    component = new SPNFeatureCarouselComponent(cdr);
    component.carousel = { length: 3 } as QueryList<SfngTabComponent>;
    activateTab = jasmine.createSpy('activateTab');
    component.tabGroup = { activateTab } as unknown as SfngTabGroupComponent;
  });

  afterEach(() => {
    document.documentElement.dir = originalDirection;
  });

  it('keeps next and previous animation directions in LTR, including wraparound', () => {
    document.documentElement.dir = 'ltr';
    component.currentIndex = 1;

    component.openTab(2);
    component.openTab(0);
    component.openTab(3);
    component.openTab(-1);

    expect(activateTab.calls.allArgs()).toEqual([
      [2, 'left'],
      [0, 'right'],
      [0, 'left'],
      [2, 'right'],
    ]);
  });

  it('mirrors next and previous animation directions in RTL, including wraparound', () => {
    document.documentElement.dir = 'rtl';
    component.currentIndex = 1;

    component.openTab(2);
    component.openTab(0);
    component.openTab(3);
    component.openTab(-1);

    expect(activateTab.calls.allArgs()).toEqual([
      [2, 'right'],
      [0, 'left'],
      [0, 'right'],
      [2, 'left'],
    ]);
  });
});
