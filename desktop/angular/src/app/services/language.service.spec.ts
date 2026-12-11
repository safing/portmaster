import { TestBed } from '@angular/core/testing';
import { LanguageService } from './language.service';

describe('LanguageService', () => {
  const storageKey = 'portmaster.ui-language';

  beforeEach(() => {
    localStorage.removeItem(storageKey);
    document.documentElement.lang = 'en';
    document.documentElement.dir = 'ltr';
    TestBed.configureTestingModule({});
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
    expect(reloadPage).not.toHaveBeenCalled();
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
