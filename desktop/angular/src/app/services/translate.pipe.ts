import { ChangeDetectorRef, OnDestroy, Pipe, PipeTransform } from '@angular/core';
import { Subscription } from 'rxjs';
import { LanguageService } from './language.service';

/** Runtime source-string translation pipe; English remains the safe fallback. */
@Pipe({ name: 'pmTranslate', pure: false })
export class PortmasterTranslatePipe implements PipeTransform, OnDestroy {
  private readonly languageSubscription: Subscription;

  constructor(private readonly language: LanguageService, private readonly cdr: ChangeDetectorRef) {
    this.languageSubscription = this.language.language$.subscribe(() => this.cdr.markForCheck());
  }

  transform(source: string | null | undefined): string {
    return this.language.translate(source);
  }

  ngOnDestroy(): void {
    this.languageSubscription.unsubscribe();
  }
}
