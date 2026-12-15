import { formatDate } from '@angular/common';
import { TestBed } from '@angular/core/testing';
import { NzI18nService, ar_EG, en_GB } from 'ng-zorro-antd/i18n';
import { LanguageService } from './language.service';

describe('LanguageService', () => {
  const storageKey = 'portmaster.ui-language';
  let nzI18nService: jasmine.SpyObj<NzI18nService>;

  beforeEach(() => {
    localStorage.removeItem(storageKey);
    document.documentElement.lang = 'en';
    document.documentElement.dir = 'ltr';
    nzI18nService = jasmine.createSpyObj<NzI18nService>('NzI18nService', ['setLocale']);
    TestBed.configureTestingModule({ providers: [{ provide: NzI18nService, useValue: nzI18nService }] });
  });

  afterEach(() => {
    localStorage.removeItem(storageKey);
    TestBed.resetTestingModule();
  });

  it('defaults to English and keeps unknown phrases as a safe fallback', () => {
    const service = TestBed.inject(LanguageService);

    expect(service.language).toBe('en');
    expect(service.translate('Check for Updates')).toBe('Check for Updates');
    expect(service.translate('Untranslated phrase')).toBe('Untranslated phrase');
    expect(document.documentElement.lang).toBe('en');
    expect(document.documentElement.dir).toBe('ltr');
  });

  it('keeps the in-session choice and skips reload when localStorage is unavailable', () => {
    const service = TestBed.inject(LanguageService);
    const reloadPage = spyOn<any>(service, 'reloadPage');
    spyOn(window.localStorage, 'setItem').and.throwError('storage disabled');
    spyOn(console, 'warn');

    service.setLanguage('ar');

    expect(service.language).toBe('ar');
    expect(document.documentElement.lang).toBe('ar');
    expect(document.documentElement.dir).toBe('rtl');
    expect(nzI18nService.setLocale).toHaveBeenCalledWith(ar_EG);
    expect(reloadPage).not.toHaveBeenCalled();
  });

  it('formats a nonempty Arabic history date range when localStorage is unavailable', () => {
    const service = TestBed.inject(LanguageService);
    spyOn(window.localStorage, 'setItem').and.throwError('storage disabled');
    spyOn(console, 'warn');

    service.setLanguage('ar');

    const from = new Date(2024, 0, 1);
    const to = new Date(2024, 0, 7);
    expect(formatDate(from, 'medium', 'ar')).toBeTruthy();
    expect(formatDate(to, 'medium', 'ar')).toBeTruthy();
  });

  it('restores the English ng-zorro locale when saving the in-session choice fails', () => {
    const service = TestBed.inject(LanguageService);
    spyOn(window.localStorage, 'setItem').and.throwError('storage disabled');
    spyOn(console, 'warn');

    service.setLanguage('ar');
    service.setLanguage('en');

    expect(nzI18nService.setLocale).toHaveBeenCalledWith(ar_EG);
    expect(nzI18nService.setLocale).toHaveBeenCalledWith(en_GB);
    expect(document.documentElement.lang).toBe('en');
    expect(document.documentElement.dir).toBe('ltr');
  });

  it('restores Arabic, applies RTL metadata, and returns localized phrases', () => {
    localStorage.setItem(storageKey, 'ar');
    const service = TestBed.inject(LanguageService);

    expect(service.language).toBe('ar');
    expect(service.isArabic).toBeTrue();
    expect(service.translate('Check for Updates')).toBe('التحقق من وجود تحديثات');
    expect(service.translate('Untranslated phrase')).toBe('Untranslated phrase');
    expect(document.documentElement.lang).toBe('ar');
    expect(document.documentElement.dir).toBe('rtl');
    expect(document.documentElement.dataset['uiLanguage']).toBe('ar');
  });
});
