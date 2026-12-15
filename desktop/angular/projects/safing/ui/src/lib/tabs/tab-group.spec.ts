import { ChangeDetectorRef } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { ActivatedRoute, Router } from '@angular/router';
import { SfngTabGroupComponent } from './tab-group';

describe('SfngTabGroupComponent', () => {
  let component: SfngTabGroupComponent;

  beforeEach(() => {
    document.documentElement.dir = 'ltr';
    TestBed.configureTestingModule({
      providers: [
        SfngTabGroupComponent,
        { provide: ActivatedRoute, useValue: {} },
        { provide: Router, useValue: {} },
        { provide: ChangeDetectorRef, useValue: {} },
      ],
    });
    component = TestBed.inject(SfngTabGroupComponent);
  });

  afterEach(() => {
    TestBed.resetTestingModule();
    document.documentElement.dir = 'ltr';
  });

  it('updates keyboard navigation to follow the current document direction', () => {
    const keymanager = {
      withHorizontalOrientation: jasmine.createSpy('withHorizontalOrientation'),
    };
    (component as any).keymanager = keymanager;

    (component as any).updateKeyManagerDirection();
    expect(keymanager.withHorizontalOrientation).toHaveBeenCalledWith('ltr');

    document.documentElement.dir = 'rtl';
    (component as any).updateKeyManagerDirection();
    expect(keymanager.withHorizontalOrientation).toHaveBeenCalledWith('rtl');
  });
});
